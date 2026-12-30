package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/plans"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/spf13/cobra"
)

var (
	agentMaxIter      int
	agentYes          bool
	agentAllowOutside bool
	agentTools        []string
	agentPlan         bool
	agentFromPlan     string
)

var agentCmd = &cobra.Command{
	Use:     "agent [task]",
	Aliases: []string{"do"},
	Short:   "Run a multi-step agentic task using tools",
	Long: `Run an agentic loop where the model can read and write files, run shell
commands, and fetch URLs to accomplish a task.

Write and command-execution tools ask for confirmation before running (unless
--yes is given or confirm_commands is disabled). File access is restricted to
the current working directory unless --allow-outside is set.

The task is the argument or, without one, what is piped in. With an argument,
standard input is left for the answers to the confirmations.

Examples:
  lt agent "create a hello.txt file containing 'hi', then read it back"
  lt agent --yes "list the Go files under internal and summarize them"
  lt do "fix the failing test in cmd.go"
  lt agent --plan "add a retry flag to the fetcher"   # investigate, save a plan
  lt agent --from-plan last                            # carry the saved plan out`,
	Args: cobra.MaximumNArgs(1),
	RunE: runAgent,
}

func init() {
	agentCmd.Flags().IntVar(&agentMaxIter, "max-iterations", agent.DefaultMaxIterations, "Maximum model round-trips")
	agentCmd.Flags().BoolVarP(&agentYes, "yes", "y", false, "Skip confirmation prompts for write/exec tools")
	agentCmd.Flags().BoolVar(&agentAllowOutside, "allow-outside", false, "Allow file access outside the working directory")
	agentCmd.Flags().StringSliceVar(&agentTools, "tools", nil, "Restrict to a comma-separated subset of tools")
	agentCmd.Flags().BoolVar(&agentPlan, "plan", false, "Investigate with read-only tools and save a plan instead of acting")
	agentCmd.Flags().StringVar(&agentFromPlan, "from-plan", "", "Carry out a saved plan (name or \"last\") instead of a new task")
	agentCmd.Flags().StringVar(&sessionName, "session", "", "Reuse and extend a named session for context")
	rootCmd.AddCommand(agentCmd)
}

func runAgent(cmd *cobra.Command, args []string) error {
	if agentPlan && agentFromPlan != "" {
		return fmt.Errorf("--plan and --from-plan cannot be combined")
	}
	// Settle the task first: starting servers and asking for the context
	// window is pointless when there is nothing to do.
	rawTask, task, err := agentTask(args)
	if err != nil {
		return err
	}
	return runAgentTask(rawTask, task)
}

// runAgentTask runs the agent on a task. rawTask is what a saved plan is
// called after.
func runAgentTask(rawTask, task string) error {
	// The first Ctrl+C ends the run in order, the second one at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	context.AfterFunc(ctx, stop)
	rt, err := newAgentRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.cleanup()
	if len(agentTools) > 0 && len(rt.full.List()) == 0 {
		return fmt.Errorf("no known tools matched --tools %v", agentTools)
	}

	// Count tool invocations so we can warn if the endpoint silently ignored
	// the tools parameter (i.e. doesn't support function calling).
	logAudit := auditLogger()
	var toolCalls int
	audit := func(e agent.AuditEntry) {
		if isToolInvocation(e) {
			toolCalls++
		}
		logAudit(e)
	}

	// Checkpoint manager (best-effort; nil disables checkpointing). The
	// emitter takes the snapshot lazily, just before the first mutating tool
	// of the run, so users can undo mutations. It gets the FULL registry so
	// it also sees writes made through subagents.
	cpMgr, _ := newCheckpointManager()
	tr := newCheckpointEmitter(plainAgentPrinter(os.Stdout), rt.full, cpMgr)

	a := rt.newAgent()
	a.Emit = tr.emit
	a.Confirm, a.Review = plainApproval(agentStdin(), os.Stdout)
	a.Audit = audit
	rt.setPlanMode(a, agentPlan)
	base := agentSystemPrompt(rt.full)
	if agentPlan {
		base += planModePrompt
	}

	var result string
	if sessionName != "" {
		// Carry prior session context and persist the full exchange.
		prior, lerr := loadSession(sessionName)
		if lerr != nil {
			return lerr
		}
		if len(prior) == 0 {
			prior = []client.ChatMessage{{Role: "system", Content: base}}
		} else if agentPlan {
			// A resumed session keeps the system message it was started with.
			task = planModePrompt + "\n" + task
		}
		prior = append(prior, client.ChatMessage{Role: "user", Content: task})
		updated, out, rerr := a.RunTurn(ctx, rt.withProjectContext(ctx, prior))
		tr.finish()
		if rerr != nil {
			// What was done so far stays in the session, so "go on" works.
			if kept, ok := agent.KeepUnfinished(updated, rerr); ok {
				if serr := saveSession(sessionName, cfg.Model, kept); serr != nil {
					printWarning("Could not save session: %v", serr)
				}
			}
			return rerr
		}
		result = out
		if serr := saveSession(sessionName, cfg.Model, updated); serr != nil {
			printWarning("Could not save session: %v", serr)
		}
	} else {
		a.SystemPrompt = base
		first := rt.withProjectContext(ctx, []client.ChatMessage{{Role: "user", Content: task}})
		out, rerr := a.Run(ctx, first[0].Content)
		tr.finish()
		if rerr != nil {
			return rerr
		}
		result = out
	}

	if agentPlan {
		notice, serr := savePlan(rawTask, result)
		if serr != nil {
			return serr
		}
		printSuccess("\n%s", notice)
		return nil
	}

	// Carrying a plan out without tools is as wrong as any other task without
	// them; only planning may need none.
	if toolCalls == 0 {
		printWarning("\n⚠️  The model did not call any tools: it answered from what it was given. If it says that it changed or checked something, it did not. `lt doctor` tests whether your model and server support tools.")
	} else if strings.TrimSpace(result) == "" {
		printSuccess("\n✓ Done")
	}
	return nil
}

// agentTask returns what the user asked for: raw as typed (the name a saved
// plan gets), and task as it is sent, with references expanded or, with
// --from-plan, built from the plan.
func agentTask(args []string) (raw, task string, err error) {
	if agentFromPlan == "" {
		if raw, err = getQuestion(args); err != nil {
			return "", "", err
		}
		if strings.TrimSpace(raw) == "" {
			return "", "", fmt.Errorf("no task provided")
		}
		if len(args) == 0 {
			return raw, raw, nil // piped text names no files to read
		}
		task, err = expandReferences(raw)
		return raw, task, err
	}

	p, err := plans.Load(agentFromPlan)
	if err != nil {
		return "", "", err
	}
	extra := ""
	if len(args) > 0 {
		if extra, err = expandReferences(args[0]); err != nil {
			return "", "", err
		}
	}
	printInfo("Running plan %s\n", p.Name)
	if cwd, cerr := os.Getwd(); cerr == nil && p.CWD != "" && !samePath(p.CWD, cwd) {
		printWarning("Plan %s was made in %s, not in this folder.", p.Name, p.CWD)
	}
	return p.Task, composePlanTask(p, extra), nil
}

// samePath compares two folders; Windows ignores case.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b))
}

// composePlanTask turns a saved plan into the task text for carrying it out:
// the original task, the plan itself, and an instruction to execute it
// against the current state of the files.
func composePlanTask(p plans.Plan, extra string) string {
	var b strings.Builder
	b.WriteString(p.Task)
	b.WriteString("\n\n# Plan\n")
	b.WriteString(p.Body)
	b.WriteString("\n\nCarry out this plan. Check the current files first, in case they changed since the plan was written.")
	if strings.TrimSpace(extra) != "" {
		b.WriteString("\n\nAdditional instructions: ")
		b.WriteString(extra)
	}
	return b.String()
}

// agentSystemPrompt returns the system prompt for the agent. Roles override it
// (wired in Phase 2 via activeRole).
func agentSystemPrompt(reg *tools.Registry) string {
	if s := activeRoleSystem(); s != "" {
		return s
	}
	return agent.DefaultPromptFor(reg)
}

// auditLogPath returns the path to the agent audit log.
func auditLogPath() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "lt", "agent-audit.jsonl")
	}
	return filepath.Join(".", ".lt-agent-audit.jsonl")
}

// isToolInvocation reports whether an audit row records an actual tool call.
// The "task_metrics" and "subagent_metrics" rows carry usage accounting and
// must not be counted, or the "model did not call any tools" warning would never appear.
func isToolInvocation(e agent.AuditEntry) bool {
	return e.Tool != "task_metrics" && e.Tool != "subagent_metrics"
}

// auditLogger returns a hook that appends each tool invocation as a JSON line.
// Failures to write are silently ignored so logging never breaks a run.
func auditLogger() func(agent.AuditEntry) {
	path := auditLogPath()
	return func(e agent.AuditEntry) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		rec := struct {
			Time string `json:"time"`
			agent.AuditEntry
		}{Time: time.Now().Format(time.RFC3339), AuditEntry: e}
		if data, err := json.Marshal(rec); err == nil {
			_, _ = f.Write(append(data, '\n'))
		}
	}
}

// agentStdin is what the one-shot command reads answers from.
func agentStdin() *bufio.Reader {
	if stdinForConfirm != nil {
		return bufio.NewReader(stdinForConfirm)
	}
	return bufio.NewReader(os.Stdin)
}
