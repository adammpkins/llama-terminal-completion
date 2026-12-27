package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hooks"
	"github.com/adammpkins/llama-terminal-completion/internal/repomap"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// mapBudget bounds how long building the repository map may take: the map is
// a help, never a reason to fail a run.
const mapBudget = 3 * time.Second

// planModePrompt tells the agent to investigate read-only and answer with a
// plan only. One-shot `lt agent --plan` appends it to the system prompt; the
// REPL's /plan mode prepends it to each user message.
const planModePrompt = `
You are in PLAN MODE. You have read-only tools: investigate the repository with them, but change nothing. When you have enough information, answer with ONLY the plan, written in Markdown, containing:
- Goal: what will be achieved
- Files to change, and how, in the order you would change them
- How to verify the result
- Open questions, if any
Do not make changes yourself and do not ask to run mutating tools.`

// agentRuntime holds everything one agent conversation shares: the tool
// registry (full and read-only copies), the user's hook set, the context
// window, the API client, and the runtime cleanup. The one-shot agent and the
// line REPL build one per conversation; the Bubble Tea TUI keeps its own
// builder.
type agentRuntime struct {
	client   *client.Client
	full     *tools.Registry // every tool, including delegate_task when enabled
	readOnly *tools.Registry
	hookSet  *hooks.Set
	window   int
	cleanup  func()
}

// newAgentRuntime assembles the shared runtime: the tool registry (built-in
// tools, the --tools filter, MCP servers) from buildAgentRuntime, the user's
// hooks (a broken hooks file stops the run), and the context window (from
// config, or asked of the server when unset).
func newAgentRuntime(ctx context.Context) (*agentRuntime, error) {
	_, registry, cleanup, err := buildAgentRuntime()
	if err != nil {
		return nil, err
	}
	set, err := hooks.Load(hooks.DefaultPath())
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("loading hooks: %w", err)
	}
	c := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)
	window := cfg.ContextWindow
	if window == 0 {
		window = c.DiscoverContextWindow(ctx)
	}
	return &agentRuntime{client: c, full: registry, hookSet: set, window: window, cleanup: cleanup}, nil
}

// newAgent builds the agent for this runtime: the user's hooks wired as
// PreTool/PostTool, window discovery left to the server when the window is
// still unknown, and the delegate_task subagent tool registered when
// subagents are enabled. The read-only registry copy is refreshed here so
// plan mode can still delegate.
func (rt *agentRuntime) newAgent() *agent.Agent {
	a := &agent.Agent{
		Client:        rt.client,
		Registry:      rt.full,
		MaxIterations: agentMaxIter,
		MaxTokens:     rt.maxTokens(),
		Temperature:   cfg.Temperature,
		Stream:        cfg.Stream,
		ContextWindow: rt.window,
	}
	if !rt.hookSet.Empty() {
		a.PreTool = func(ctx context.Context, call agent.ToolCall) error {
			return rt.hookSet.Pre(ctx, hooks.Call{Tool: call.Tool, Args: call.Args, Risk: riskName(call.Risk)})
		}
		a.PostTool = func(ctx context.Context, call agent.ToolCall) string {
			errText := ""
			if call.Err != nil {
				errText = call.Err.Error()
			}
			return rt.hookSet.Post(ctx, hooks.Call{Tool: call.Tool, Args: call.Args, Risk: riskName(call.Risk), Result: call.Result, Error: errText})
		}
	}
	if rt.window == 0 {
		// Servers such as Ollama only report the window once the model is
		// loaded, so the agent asks again after its first reply.
		a.WindowFunc = rt.client.DiscoverContextWindow
	}
	if cfg.Subagents && (len(agentTools) == 0 || hasToolFilter("delegate_task")) {
		rt.full.Register(agent.NewDelegateTool(a))
	}
	rt.readOnly = rt.full.ReadOnly()
	return a
}

// maxTokens picks the per-answer token limit: agent_max_tokens when set,
// otherwise the larger of max_tokens and an automatic size derived from the
// context window (4096 when the window is unknown, else window/8 capped at
// 8192).
func (rt *agentRuntime) maxTokens() int {
	if cfg.AgentMaxTokens > 0 {
		return cfg.AgentMaxTokens
	}
	auto := 4096
	if rt.window > 0 {
		auto = rt.window / 8
		if auto > 8192 {
			auto = 8192
		}
	}
	if cfg.MaxTokens > auto {
		return cfg.MaxTokens
	}
	return auto
}

// setPlanMode swaps the agent between the full registry and its read-only
// copy. The checkpoint emitter keeps the full registry, so it still sees
// writes made through subagents.
func (rt *agentRuntime) setPlanMode(a *agent.Agent, on bool) {
	if on {
		a.Registry = rt.readOnly
	} else {
		a.Registry = rt.full
	}
}

// systemPrompt returns the conversation's system prompt: base plus, when
// cfg.RepoMap is on, a snapshot map of the repository. It is built once when
// a conversation starts so the server's prompt cache stays valid; any failure
// or timeout leaves base unchanged.
func (rt *agentRuntime) systemPrompt(ctx context.Context, base, task string) string {
	if !cfg.RepoMap {
		return base
	}
	if rt.window > 0 && rt.window < 8192 {
		return base // a map this small would cost more than it is worth
	}
	ctx, cancel := context.WithTimeout(ctx, mapBudget)
	defer cancel()
	m, ok := rt.repoMap(ctx, task)
	if !ok {
		return base
	}
	return base + "\n\n# Repository map\nA snapshot taken at the start of this conversation, listing the most used definitions; use the tools for details.\n" + m
}

// repoMap builds the repository map for the working directory. It only runs
// inside a git working tree (the folder could otherwise be the whole home
// directory) and maps only the files git tracks or would track, skipping
// every other file and every folder that holds none of them.
func (rt *agentRuntime) repoMap(ctx context.Context, task string) (string, bool) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", false
	}
	if !gitInsideWorkTree(ctx, cwd) {
		return "", false
	}
	files, err := gitTrackedFiles(ctx, cwd)
	if err != nil || len(files) == 0 {
		return "", false
	}
	listed := make(map[string]bool, len(files))
	keepDir := make(map[string]bool)
	for _, f := range files {
		listed[f] = true
		for d := path.Dir(f); d != "." && d != "/"; d = path.Dir(d) {
			keepDir[d+"/"] = true
		}
	}
	budget := 1024
	if rt.window > 0 {
		budget = rt.window / 16
		if budget < 512 {
			budget = 512
		}
		if budget > 4096 {
			budget = 4096
		}
	}
	m, err := repomap.Build(ctx, cwd, repomap.Options{
		MaxTokens: budget,
		Focus:     task,
		Skip: func(rel string) bool {
			if strings.HasSuffix(rel, "/") {
				return !keepDir[rel]
			}
			return !listed[rel]
		},
	})
	if err != nil || strings.TrimSpace(m) == "" {
		return "", false
	}
	return m, true
}

// riskName renders a tool risk level in the words hooks understand.
func riskName(r tools.RiskLevel) string {
	switch r {
	case tools.RiskWrite:
		return "write"
	case tools.RiskExec:
		return "exec"
	default:
		return "read"
	}
}

// hasToolFilter reports whether the --tools filter names the given tool.
func hasToolFilter(name string) bool {
	for _, n := range agentTools {
		if n == name {
			return true
		}
	}
	return false
}

// gitInsideWorkTree reports whether dir is inside a git working tree, running
// git directly like checkpoint does, without a shell.
func gitInsideWorkTree(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "true"
}

// gitTrackedFiles lists the files that belong to the project: tracked files
// plus untracked ones that are not ignored.
func gitTrackedFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, filepath.ToSlash(f))
		}
	}
	return files, nil
}
