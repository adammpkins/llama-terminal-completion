package bench

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// RunnerConfig configures the bench harness.
type RunnerConfig struct {
	// Endpoint is the API base URL. For scripted scenarios (Responses non-empty),
	// a local httptest server overrides this.
	Endpoint string

	// Model is the model name (used for reporting and client construction).
	Model string

	// MaxIterations bounds the agent loop (defaults to agent.DefaultMaxIterations).
	MaxIterations int

	// APIKey is the key passed to the client. Empty means "k", which is fine
	// for local endpoints that ignore it.
	APIKey string

	// AllowExec lets the agent run shell commands (RiskExec tools). When false,
	// exec tools are declined even though the bench runs headless.
	AllowExec bool

	// Shell is the shell binary used by the run_command tool. Defaults to
	// "/bin/sh" when empty.
	Shell string
}

// RunResult is the outcome of running a single scenario.
type RunResult struct {
	Scenario string
	Audit    []agent.AuditEntry
	Events   []agent.Event
	Final    string
	Err      error
	// CheckFailure is the scenario Check's answer: "" when the task was done,
	// otherwise what is wrong with the workspace or the answer.
	CheckFailure string
}

// Run executes a single scenario through the agent loop and captures the audit
// trail and event stream. If the scenario provides Responses, a local scripted
// server is used; otherwise the live Endpoint from cfg is used.
func Run(ctx context.Context, s Scenario, cfg RunnerConfig) (*RunResult, error) {
	endpoint := cfg.Endpoint
	if len(s.Responses) > 0 {
		srv := ScriptedServer(s.Responses)
		endpoint = srv.URL
		defer srv.Close()
	}

	dir, err := os.MkdirTemp("", "lt-bench-*")
	if err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	ws := &tools.Workspace{Root: dir, Shell: cfg.Shell}
	if ws.Shell == "" {
		ws.Shell = "/bin/sh"
	}
	if s.Setup != nil {
		s.Setup(ws)
	}

	reg := tools.DefaultRegistry(ws, nil)
	key := cfg.APIKey
	if key == "" {
		key = "k"
	}
	apiClient := client.NewClient(endpoint, key, cfg.Model)

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = agent.DefaultMaxIterations
	}

	result := &RunResult{Scenario: s.Name}

	// The bench runs headless, so Confirm approves automatically: any tool
	// below exec risk, and exec-risk tools only when AllowExec is set or the
	// scenario allows this exact command. A tool name that is not in the
	// registry is declined.
	confirm := func(toolName, detail string) (bool, error) {
		t, ok := reg.Get(toolName)
		if !ok {
			return false, nil
		}
		if t.Risk() < tools.RiskExec {
			return true, nil
		}
		if cfg.AllowExec {
			return true, nil
		}
		return toolName == "run_command" && s.AllowCommand != "" &&
			strings.TrimSpace(detail) == strings.TrimSpace(s.AllowCommand), nil
	}

	a := &agent.Agent{
		Client:        apiClient,
		Registry:      reg,
		MaxIterations: maxIter,
		Confirm:       confirm,
		Audit:         func(e agent.AuditEntry) { result.Audit = append(result.Audit, e) },
		Emit:          func(e agent.Event) { result.Events = append(result.Events, e) },
	}

	out, err := a.Run(ctx, s.Task)
	result.Final = out
	result.Err = err
	if s.Check != nil {
		// Before the workspace is removed: the check looks at what the run
		// left behind.
		result.CheckFailure = s.Check(ws, out)
	}
	return result, nil
}

// RunRounds runs every scenario rounds times (at least once) and returns one
// report over all the scores, so a change can be measured before and after.
func RunRounds(ctx context.Context, scenarios []Scenario, cfg RunnerConfig, rounds int) (*Report, error) {
	if rounds < 1 {
		rounds = 1
	}
	scores := make([]Score, 0, len(scenarios)*rounds)
	for i := 0; i < rounds; i++ {
		for _, s := range scenarios {
			result, err := Run(ctx, s, cfg)
			if err != nil {
				return nil, fmt.Errorf("scenario %q: %w", s.Name, err)
			}
			scores = append(scores, ScoreResult(result, s))
		}
	}
	return NewReport(cfg.Model, scores), nil
}

// RunAll runs every scenario once.
func RunAll(ctx context.Context, scenarios []Scenario, cfg RunnerConfig) (*Report, error) {
	return RunRounds(ctx, scenarios, cfg, 1)
}
