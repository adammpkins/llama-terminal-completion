package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/plans"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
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
	ctx := context.Background()

	rt, err := newAgentRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.cleanup()
	if len(agentTools) > 0 && len(rt.full.List()) == 0 {
		return fmt.Errorf("no known tools matched --tools %v", agentTools)
	}

	// planRun marks runs that may legitimately use no tools at all (planning
	// and carrying a plan out), so the "did not call any tools" warning is
	// suppressed for them.
	planRun := agentPlan || agentFromPlan != ""
	var rawTask, task string
	if agentFromPlan != "" {
		p, lerr := plans.Load(agentFromPlan)
		if lerr != nil {
			return lerr
		}
		printInfo("Running plan %s\n", p.Name)
		if cwd, cerr := os.Getwd(); cerr == nil && p.CWD != "" && p.CWD != cwd {
			printWarning("Plan %s was made in %s, not in this folder.", p.Name, p.CWD)
		}
		rawTask = p.Task
		task = composePlanTask(p, extraInstructions(args))
	} else {
		task, err = getQuestion(args)
		if err != nil {
			return err
		}
		if strings.TrimSpace(task) == "" {
			return fmt.Errorf("no task provided")
		}
		rawTask = task
		if task, err = expandReferences(task); err != nil {
			return err
		}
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
	a.Confirm = agentConfirmFunc()
	a.Audit = audit
	base := agentSystemPrompt()
	if agentPlan {
		base += planModePrompt
	}
	// Built once per conversation start, so the server's prompt cache stays
	// valid; a resumed session keeps the system message it already has.
	a.SystemPrompt = rt.systemPrompt(ctx, base, task)
	if agentPlan {
		rt.setPlanMode(a, true)
	}

	var result string
	if sessionName != "" {
		// Carry prior session context and persist the full exchange.
		prior, lerr := loadSession(sessionName)
		if lerr != nil {
			return lerr
		}
		if len(prior) == 0 {
			prior = []client.ChatMessage{{Role: "system", Content: a.SystemPrompt}}
		}
		prior = append(prior, client.ChatMessage{Role: "user", Content: task})
		updated, out, rerr := a.RunTurn(ctx, prior)
		tr.finish()
		if rerr != nil {
			return rerr
		}
		result = out
		if serr := saveSession(sessionName, cfg.Model, updated); serr != nil {
			printWarning("Could not save session: %v", serr)
		}
	} else {
		out, rerr := a.Run(ctx, task)
		tr.finish()
		if rerr != nil {
			return rerr
		}
		result = out
	}

	if agentPlan {
		if strings.TrimSpace(result) == "" {
			printWarning("No plan was produced.")
		} else {
			cwd, _ := os.Getwd()
			saved, serr := plans.Save(plans.Plan{Task: rawTask, CWD: cwd, Model: cfg.Model, Body: result})
			if serr != nil {
				printWarning("Could not save plan: %v", serr)
			} else {
				printSuccess("Plan saved as %s", saved.Name)
			}
		}
	}

	if toolCalls == 0 && !planRun {
		printWarning("\n⚠️  The model did not call any tools. If your endpoint doesn't support function calling, the agent cannot act (and may describe actions it didn't take). Use a tool-capable model/endpoint.")
	} else if !planRun && strings.TrimSpace(result) == "" {
		printSuccess("\n✓ Done")
	}
	return nil
}

// extraInstructions returns the optional extra task argument of a --from-plan
// run, with @file references expanded like the main task.
func extraInstructions(args []string) string {
	if len(args) == 0 {
		return ""
	}
	extra, err := expandReferences(args[0])
	if err != nil {
		return args[0]
	}
	return extra
}

// composePlanTask turns a saved plan into the task text for carrying it out:
// the original task, the plan itself, and an instruction to execute it
// against the current state of the files.
func composePlanTask(p plans.Plan, extra string) string {
	var b strings.Builder
	b.WriteString(p.Task)
	b.WriteString("\n\n")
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
func agentSystemPrompt() string {
	if s := activeRoleSystem(); s != "" {
		return s
	}
	return agent.DefaultSystemPrompt
}

// auditLogPath returns the path to the agent audit log.
func auditLogPath() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "lt", "agent-audit.jsonl")
	}
	return filepath.Join(".", ".lt-agent-audit.jsonl")
}

// isToolInvocation reports whether an audit row records an actual tool call.
// The per-task "task_metrics" row carries usage accounting and must not be
// counted, or the "model did not call any tools" warning would never appear.
func isToolInvocation(e agent.AuditEntry) bool {
	return e.Tool != "task_metrics"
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

// agentConfirmFunc builds the confirmation callback honoring --yes and
// confirm_commands, and warning on dangerous shell commands.
func agentConfirmFunc() agent.ConfirmFunc {
	if agentYes || !cfg.ConfirmCommands {
		return nil // auto-approve
	}
	return func(action, detail string) (bool, error) {
		fmt.Println()
		printInfo(fmt.Sprintf("%s\n", action))
		if detail != "" {
			fmt.Println(detail)
		}
		if action == "run_command" && shellrun.IsDangerous(detail) {
			printWarning("⚠️  This command may be dangerous!")
		}
		return shellrun.Confirm("Proceed? [y/N]: ", stdinForConfirm, os.Stdout)
	}
}
