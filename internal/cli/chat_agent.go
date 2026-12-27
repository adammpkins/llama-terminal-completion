package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// buildAgentRuntime assembles the workspace + tool registry shared by every
// agent frontend (one-shot `agent`, the plain REPL, and the Bubble Tea TUI):
// built-in tools, an optional rag_search tool, and any mounted MCP servers. The
// returned cleanup closes MCP sessions and must be called by the caller.
func buildAgentRuntime() (*tools.Workspace, *tools.Registry, func(), error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, func() {}, fmt.Errorf("cannot determine working directory: %w", err)
	}
	ws := &tools.Workspace{Root: cwd, AllowOutside: agentAllowOutside, Shell: cfg.Shell}
	registry := tools.DefaultRegistry(ws, nil)
	if len(agentTools) > 0 {
		registry = registry.Filter(agentTools)
	}
	if ragFlag != "" {
		registry.Register(&ragSearchTool{index: ragFlag})
	}
	cleanup, err := mountMCP(context.Background(), mcpServers, registry)
	if err != nil {
		return nil, nil, func() {}, err
	}
	return ws, registry, cleanup, nil
}

// runAgenticChat is an interactive REPL where each turn can use tools (read,
// write, run_command, web_fetch, plus any --mcp/--rag tools). It preserves
// conversation context across turns via agent.RunTurn. Tool confirmations are
// read from the same reader as the prompt to avoid double-buffering stdin.
func runAgenticChat(reader *bufio.Reader, output io.Writer) error {
	ctx := context.Background()
	rt, err := newAgentRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.cleanup()

	// Checkpoint manager so each mutating turn is snapshotted.
	cpMgr, _ := newCheckpointManager()

	// The printer renders the event stream; every turn gets a fresh
	// checkpoint emitter wrapped around this same printer, so wrappers never
	// pile up across turns.
	printer := plainAgentPrinter(output)

	a := rt.newAgent()
	a.Emit = printer
	a.Confirm = replConfirm(reader, output)
	a.Audit = auditLogger()

	base := agentSystemPrompt()

	// The system prompt (with the repo map) is built when the first message
	// is sent, with that message as the task focus; /clear starts over. A
	// resumed conversation keeps the system message it was started with.
	messages := []client.ChatMessage{}
	sysReady := false

	// Resume from a named session if --session was given.
	if sessionName != "" {
		sess, lerr := loadSessionFull(sessionName)
		if lerr != nil {
			return lerr
		}
		if sess != nil {
			if notice := sessionMismatchNotice(sess.Model, cfg.Model); notice != "" {
				_, _ = fmt.Fprintln(output, notice)
				_, _ = fmt.Fprintln(output)
			}
			if len(sess.Messages) > 0 {
				messages = ensureSystemMessage(base, sess.Messages)
				sysReady = true
			}
		}
		// Persist the session when the loop exits.
		defer func() {
			if serr := saveSession(sessionName, cfg.Model, messages); serr != nil {
				_, _ = fmt.Fprintf(output, "Could not save session: %v\n", serr)
			}
		}()
	}

	planMode, havePlan := false, false

	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "╭────────────────────────────────────────────────────╮")
	_, _ = fmt.Fprintln(output, "│           LlamaTerm Agentic Chat (tools)           │")
	_, _ = fmt.Fprintln(output, "│   'exit' to quit · /clear · /tools · /undo · /plan │")
	_, _ = fmt.Fprintln(output, "╰────────────────────────────────────────────────────╯")
	_, _ = fmt.Fprintf(output, "  Model: %s    Tools: %d\n", cfg.Model, len(rt.full.List()))
	if sessionName != "" {
		_, _ = fmt.Fprintf(output, "  Session: %s\n", sessionName)
	}
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output)

	for {
		prompt := "You: "
		if planMode {
			prompt = "You (plan): "
		}
		_, _ = fmt.Fprint(output, prompt)
		input, err := reader.ReadString('\n')
		if err != nil {
			return nil // EOF
		}
		input = strings.TrimSpace(input)

		send := true
		switch {
		case input == "":
			send = false
		case input == "exit" || input == "quit" || input == "q":
			_, _ = fmt.Fprintln(output, "\nGoodbye! 👋")
			return nil
		case input == "/clear":
			messages = nil
			havePlan = false
			sysReady = false
			_, _ = fmt.Fprintln(output, "Chat history cleared.")
			send = false
		case input == "/tools":
			for _, t := range a.Registry.List() {
				_, _ = fmt.Fprintf(output, "  %-16s %s\n", t.Name(), t.Description())
			}
			send = false
		case input == "/undo":
			printUndoList(output, cpMgr)
			send = false
		case input == "/help":
			_, _ = fmt.Fprintln(output, "Commands: exit · /clear · /tools · /undo · /plan · /help")
			send = false
		case input == "/plan" || strings.HasPrefix(input, "/plan "):
			rest := strings.TrimSpace(strings.TrimPrefix(input, "/plan"))
			switch rest {
			case "":
				planMode = true
				rt.setPlanMode(a, true)
				_, _ = fmt.Fprintln(output, "Plan mode on: read-only tools until /plan off or /plan run.")
				send = false
			case "off":
				planMode = false
				rt.setPlanMode(a, false)
				_, _ = fmt.Fprintln(output, "Plan mode off.")
				send = false
			case "run":
				if !havePlan {
					_, _ = fmt.Fprintln(output, "No plan yet. Turn plan mode on with /plan and describe the task.")
					send = false
					break
				}
				// End plan mode and carry the plan out.
				havePlan = false
				planMode = false
				rt.setPlanMode(a, false)
				input = planRunPrompt
			default:
				_, _ = fmt.Fprintln(output, "Usage: /plan · /plan off · /plan run")
				send = false
			}
		}
		if !send {
			continue
		}

		rawInput := input
		// Inline @file/@url references like the other commands.
		if expanded, eerr := expandReferences(input); eerr == nil {
			input = expanded
		}

		if !sysReady {
			messages = append([]client.ChatMessage{{Role: "system", Content: rt.systemPrompt(ctx, base, input)}}, messages...)
			sysReady = true
		}

		sent := input
		if planMode {
			sent = planModePrompt + "\n" + input
		}

		// A fresh checkpoint emitter per turn, around the same printer. It
		// takes the snapshot lazily, just before the first mutating tool of
		// the turn. The FULL registry: subagent writes must be seen too.
		tr := newCheckpointEmitter(printer, rt.full, cpMgr)
		a.Emit = tr.emit

		messages = append(messages, client.ChatMessage{Role: "user", Content: sent})
		_, _ = fmt.Fprint(output, "\nAssistant: ")
		updated, out, rerr := a.RunTurn(context.Background(), messages)
		tr.finish()
		if rerr != nil {
			// Structured agent failures are rendered in-band by the printer
			// (code banner); anything else is a plain error.
			var fe *agent.FailureError
			if !errors.As(rerr, &fe) {
				_, _ = fmt.Fprintf(output, "\nError: %v\n", rerr)
			}
			// A retries-exhausted fallback produced a real answer: keep it in
			// history rather than dropping the turn.
			if fe != nil && fe.Code == agent.FailureRetriesExhausted && strings.TrimSpace(out) != "" {
				messages = updated
				_, _ = fmt.Fprintln(output)
				continue
			}
			// Drop the failed user turn so history stays consistent.
			messages = messages[:len(messages)-1]
			_, _ = fmt.Fprintln(output)
			continue
		}
		messages = updated
		if planMode {
			notice, serr := savePlan(rawInput, out)
			if serr != nil {
				notice = "Could not save it: " + serr.Error()
			}
			havePlan = strings.TrimSpace(out) != ""
			_, _ = fmt.Fprintln(output, notice+"\nOr continue here with /plan run")
		}
		_, _ = fmt.Fprintln(output) // blank line between turns (EventDone already added one)
	}
}

// plainAgentPrinter renders agent events to a plain writer (the line-based
// frontend). It is the text counterpart to the Bubble Tea frontend; both
// consume the same agent.Event stream. It tracks whether the turn produced any
// output so an empty turn (common with reasoning models that exhaust the token
// budget) is reported rather than leaving the user staring at silence.
func plainAgentPrinter(w io.Writer) func(agent.Event) {
	produced := false
	return func(e agent.Event) {
		switch e.Kind {
		case agent.EventStarted:
			produced = false
		case agent.EventToken:
			if strings.TrimSpace(e.Token) != "" {
				produced = true
			}
			_, _ = fmt.Fprint(w, e.Token)
		case agent.EventCompacted:
			_, _ = fmt.Fprintf(w, "\033[2m↻ context compacted: about %s → %s tokens\033[0m\n", formatThousands(int64(e.TokensBefore)), formatThousands(int64(e.TokensAfter)))
		case agent.EventToolRequested:
			produced = true
			if e.Agent != "" {
				// Subagent calls are indented under the main agent's line.
				_, _ = fmt.Fprintf(w, "\033[96m  ↳ %s %s\033[0m\n", e.Tool, e.Args)
			} else {
				_, _ = fmt.Fprintf(w, "\033[96m→ %s %s\033[0m\n", e.Tool, e.Args)
			}
		case agent.EventToolResult:
			if e.Declined {
				_, _ = fmt.Fprint(w, "  (declined by user)\n")
			} else if e.Err != nil {
				// A hook blocked the call; show its reason next to the line.
				if msg := e.Err.Error(); isHookBlock(msg) {
					_, _ = fmt.Fprintf(w, "  (%s)\n", msg)
				}
			}
		case agent.EventError:
			if e.Code != "" {
				_, _ = fmt.Fprintf(w, "\nError [%s]: %v\n", e.Code, e.Err)
			} else {
				_, _ = fmt.Fprintf(w, "\nError: %v\n", e.Err)
			}
		case agent.EventDone:
			if e.Code != "" {
				_, _ = fmt.Fprintf(w, "\n⚠ finished with failure [%s]\n", e.Code)
			} else if !produced {
				_, _ = fmt.Fprint(w, "(no response — the model returned nothing. Try a higher --max-tokens or a non-reasoning model.)\n")
			}
			_, _ = fmt.Fprintln(w)
			// Display per‑task metering if available.
			if e.Usage.TotalTokens > 0 || e.DurationMs > 0 {
				_, _ = fmt.Fprintf(w, "Tokens: prompt %d, completion %d, total %d | Time: %.2fs | Cost: $%.2f\n", e.Usage.PromptTokens, e.Usage.CompletionTokens, e.Usage.TotalTokens, float64(e.DurationMs)/1000.0, e.Cost)
			}
		}
	}
}

// isHookBlock reports whether a tool error is a hook refusing the call. Other
// tool errors are for the model, which can react to them.
func isHookBlock(msg string) bool {
	return strings.HasPrefix(msg, "blocked by hook") || strings.HasPrefix(msg, "hook ")
}

// replConfirm returns a ConfirmFunc that reads y/n from the REPL's reader so it
// does not double-buffer stdin against the main prompt loop.
func replConfirm(reader *bufio.Reader, output io.Writer) agent.ConfirmFunc {
	if agentYes || !cfg.ConfirmCommands {
		return nil
	}
	return func(action, detail string) (bool, error) {
		_, _ = fmt.Fprintln(output)
		printInfo(fmt.Sprintf("%s\n", action))
		if detail != "" {
			_, _ = fmt.Fprintln(output, detail)
		}
		if action == "run_command" && shellrun.IsDangerous(detail) {
			printWarning("⚠️  This command may be dangerous!")
		}
		_, _ = fmt.Fprint(output, "Proceed? [y/N]: ")
		resp, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return false, err
		}
		resp = strings.TrimSpace(strings.ToLower(resp))
		return resp == "y" || resp == "yes", nil
	}
}
