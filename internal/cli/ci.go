package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/spf13/cobra"
)

// ciCheckOutput is how much of a failed check's output the agent gets back.
const ciCheckOutput = 4000

// ciPrompt tells the model that it runs without anybody watching.
const ciPrompt = `
You run unattended: nobody can answer questions or approve anything. Do what your tools allow and end with the result.`

const ciReadOnlyPrompt = ` You can only read. Report what you find; never claim to have changed anything.`

// ciOptions are the flags of lt ci.
type ciOptions struct {
	write     bool
	allowExec bool
	json      bool
	check     string
	retries   int
	timeout   time.Duration
}

var ciFlags ciOptions

var ciCmd = &cobra.Command{
	Use:   "ci [task | -]",
	Short: "Run the agent unattended, for scripts, git hooks and CI",
	Long: `Run the agent on a task without ever asking a question.

By default the agent can only read. --write lets it change files in this
folder, --allow-exec lets it run shell commands too; commands that look
dangerous are refused even then. The answer goes to standard output, progress
to standard error. "-" reads the task from standard input as it is.

--check runs a command after the agent is done, and the run only succeeds when
it exits with 0. With --write a failing check goes back to the agent, up to
--retries times.

Exit codes: 0 success, 1 error, failed check or timeout, 3 to 6 as in lt agent.

Examples:
  lt ci "List the exported functions that have no doc comment"
  lt ci --write --check "go test ./..." "Fix the failing tests"
  (echo "Review this change:"; git diff main) | lt ci -
  lt ci --json "Is the README still correct?"`,
	Args: cobra.MaximumNArgs(1),
	RunE: runCI,
}

func init() {
	f := ciCmd.Flags()
	f.BoolVar(&ciFlags.write, "write", false, "Let the agent change files in this folder")
	f.BoolVar(&ciFlags.allowExec, "allow-exec", false, "Let the agent change files and run shell commands")
	f.BoolVar(&ciFlags.json, "json", false, "Print one JSON object per line instead of text")
	f.StringVar(&ciFlags.check, "check", "", "Command that must exit with 0 after the agent is done")
	f.IntVar(&ciFlags.retries, "retries", 2, "How often a failing check goes back to the agent")
	f.DurationVar(&ciFlags.timeout, "timeout", 30*time.Minute, "Time limit for everything, 0 for none")
	f.IntVar(&agentMaxIter, "max-iterations", agent.DefaultMaxIterations, "Maximum model round-trips per attempt")
	f.StringSliceVar(&mcpServers, "mcp", nil, "Mount tools from these configured MCP servers (needs --allow-exec)")
	rootCmd.AddCommand(ciCmd)
}

// ciEvent is one line of --json output.
type ciEvent struct {
	Type     string `json:"type"`
	Task     string `json:"task,omitempty"`
	Model    string `json:"model,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Args     string `json:"args,omitempty"`
	Agent    string `json:"agent,omitempty"`
	OK       *bool  `json:"ok,omitempty"`
	Declined bool   `json:"declined,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ciDone is the last line of --json output, whatever happened before.
type ciDone struct {
	Type       string   `json:"type"`
	OK         bool     `json:"ok"`
	Code       string   `json:"code"`
	Result     string   `json:"result"`
	Error      string   `json:"error"`
	Tokens     int      `json:"tokens"`
	DurationMs int64    `json:"duration_ms"`
	Changed    []string `json:"changed"`
}

// ciRun is one unattended run. The agent works in a goroutine of its own,
// which a timeout leaves behind, so what both sides touch is behind mu.
type ciRun struct {
	opts     ciOptions
	out, log io.Writer

	mu      sync.Mutex
	closed  bool // nothing is printed or allowed any more
	changed map[string]bool
	tokens  int
}

func runCI(cmd *cobra.Command, args []string) error {
	r := &ciRun{opts: ciFlags, out: cmd.OutOrStdout(), log: cmd.ErrOrStderr(), changed: map[string]bool{}}
	start := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if r.opts.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.opts.timeout)
		defer cancel()
	}

	result, err := r.run(ctx, args)
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("timed out after %s", r.opts.timeout)
	case ctx.Err() != nil:
		err = errors.New("interrupted")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if !r.opts.json {
		if strings.TrimSpace(result) != "" {
			_, _ = fmt.Fprintln(r.out, strings.TrimSpace(result))
		}
		return err
	}
	done := ciDone{Type: "done", OK: err == nil, Result: result, Tokens: r.tokens, DurationMs: time.Since(start).Milliseconds(), Changed: []string{}}
	for p := range r.changed {
		done.Changed = append(done.Changed, p)
	}
	sort.Strings(done.Changed)
	if err != nil {
		done.Error = err.Error()
		var fe *agent.FailureError
		if errors.As(err, &fe) {
			done.Code = string(fe.Code)
		}
	}
	r.writeJSON(done)
	return err
}

// run does the task and its check. The answer comes back with an error too,
// when there is one.
func (r *ciRun) run(ctx context.Context, args []string) (string, error) {
	if r.opts.retries < 0 {
		return "", errors.New("--retries must not be negative")
	}
	if len(mcpServers) > 0 && !r.opts.allowExec {
		return "", errors.New("--mcp needs --allow-exec: what the tools of an MCP server do cannot be checked")
	}
	task, err := ciTask(args)
	if err != nil {
		return "", err
	}
	rt, err := newAgentRuntime(ctx)
	if err != nil {
		return "", err
	}
	defer rt.cleanup()

	cpMgr, _ := newCheckpointManager()
	emitter := newCheckpointEmitter(r.event, rt.full, cpMgr)
	defer emitter.finish()
	a := rt.newAgent()
	a.Registry = r.allowed(rt.full) // subagents get their tools from here too
	a.Confirm = r.confirm(ctx)
	a.Emit = emitter.emit
	a.Audit = auditLogger()

	r.emit(ciEvent{Type: "started", Task: task, Model: cfg.Model})
	system := agentSystemPrompt(a.Registry) + ciPrompt
	if !r.mayWrite() {
		system += ciReadOnlyPrompt
	}
	history := rt.withProjectContext(ctx, []client.ChatMessage{{Role: "system", Content: system}, {Role: "user", Content: task}})

	for attempt := 0; ; attempt++ {
		var result string
		history, result, err = r.turn(ctx, a, history)
		if err != nil {
			return result, err
		}
		if r.opts.check == "" {
			return result, nil
		}
		r.logf("check: %s\n", r.opts.check)
		output, cerr := shellrun.RunCapture(ctx, r.opts.check, cfg.Shell)
		if cerr == nil {
			return result, nil
		}
		output = lastBytes(strings.TrimSpace(output), ciCheckOutput)
		if ctx.Err() != nil || !r.mayWrite() || attempt >= r.opts.retries {
			r.logf("%s\n", output)
			return result, fmt.Errorf("the check %q failed: %w", r.opts.check, cerr)
		}
		r.logf("check failed (%v), back to the agent (%d of %d)\n", cerr, attempt+1, r.opts.retries)
		history = append(history, client.ChatMessage{Role: "user", Content: fmt.Sprintf(
			"The check `%s` failed: %v. The end of its output:\n\n%s\n\nFix the cause, then stop. The check runs again after that.", r.opts.check, cerr, output)})
	}
}

// ciTask returns the task: the argument with its references expanded, or
// standard input exactly as it is, since a diff piped in is full of "@".
func ciTask(args []string) (string, error) {
	var task string
	var err error
	if len(args) > 0 && args[0] != "-" {
		task, err = expandReferences(args[0])
	} else if stdinForQuestion != nil {
		task, err = readFromStdin(stdinForQuestion)
	} else if len(args) > 0 || stdinStatFunc() {
		task, err = readFromStdin(os.Stdin)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(task) == "" {
		return "", errors.New("no task provided")
	}
	return task, nil
}

func (r *ciRun) mayWrite() bool { return r.opts.write || r.opts.allowExec }

// allowed returns the tools this run may use. Nothing is let in because of
// what it claims to be: beyond reading, only the named tools are.
func (r *ciRun) allowed(full *tools.Registry) *tools.Registry {
	if r.opts.allowExec {
		return full
	}
	var drop []string
	for _, t := range full.List() {
		switch name := t.Name(); {
		case r.opts.write && (name == "write_file" || name == "edit_file"):
		case !r.opts.write && name == "remember":
			// Notes outlive the run, and what it read may be anybody's text.
			drop = append(drop, name)
		case t.Risk() != tools.RiskRead:
			drop = append(drop, name)
		}
	}
	return full.Without(drop...)
}

// confirm answers in place of a user: yes to every tool that was let in,
// except for dangerous commands and once the run is over.
func (r *ciRun) confirm(ctx context.Context) agent.ConfirmFunc {
	return func(action, detail string) (bool, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed || ctx.Err() != nil {
			return false, errors.New("the run is over")
		}
		return action != "run_command" || !shellrun.IsDangerous(detail), nil
	}
}

// turn runs one agent turn and gives up on it when ctx ends: a request to the
// model cannot be interrupted.
func (r *ciRun) turn(ctx context.Context, a *agent.Agent, history []client.ChatMessage) ([]client.ChatMessage, string, error) {
	type outcome struct {
		history []client.ChatMessage
		result  string
		err     error
	}
	ch := make(chan outcome, 1)
	go func() {
		h, out, err := a.RunTurn(ctx, history)
		r.mu.Lock()
		r.tokens += a.Metrics.TotalTokens
		r.mu.Unlock()
		ch <- outcome{h, out, err}
	}()
	select {
	case o := <-ch:
		if o.err == nil && ctx.Err() != nil {
			o.err = ctx.Err()
		}
		return o.history, o.result, o.err
	case <-ctx.Done():
		return history, "", ctx.Err()
	}
}

// event turns what the agent reports into output and keeps the list of
// changed files.
func (r *ciRun) event(e agent.Event) {
	switch e.Kind {
	case agent.EventToolRequested:
		if r.opts.json {
			r.emit(ciEvent{Type: "tool", Tool: e.Tool, Args: e.Args, Agent: e.Agent})
			return
		}
		r.logf("→ %s %s\n", e.Tool, e.Args)
	case agent.EventToolResult:
		ok := e.Err == nil && !e.Declined
		if ok && (e.Tool == "write_file" || e.Tool == "edit_file") {
			var arg struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(e.RawArgs, &arg) == nil && arg.Path != "" {
				r.mu.Lock()
				r.changed[arg.Path] = true
				r.mu.Unlock()
			}
		}
		msg := ""
		if e.Err != nil {
			msg = e.Err.Error()
		}
		if r.opts.json {
			r.emit(ciEvent{Type: "tool_result", Tool: e.Tool, Agent: e.Agent, OK: &ok, Declined: e.Declined, Error: msg})
			return
		}
		if e.Declined {
			r.logf("  refused: not allowed in an unattended run\n")
		} else if !ok {
			r.logf("  failed: %s\n", msg)
		}
	}
}

// emit prints a --json line; without --json it does nothing.
func (r *ciRun) emit(e ciEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.opts.json && !r.closed {
		r.writeJSON(e)
	}
}

func (r *ciRun) writeJSON(v any) {
	enc := json.NewEncoder(r.out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func (r *ciRun) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		_, _ = fmt.Fprintf(r.log, format, args...)
	}
}

// lastBytes returns at most the last n bytes of s, starting at a whole rune.
func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-n:], "")
}
