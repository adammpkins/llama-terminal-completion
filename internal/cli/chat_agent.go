package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
)

// buildAgentRuntime assembles the workspace + tool registry shared by every
// agent frontend (one-shot `agent`, the plain REPL, and the Bubble Tea TUI):
// built-in tools, an optional rag_search tool, and any mounted MCP servers. The
// returned cleanup closes MCP sessions and must be called by the caller.
func buildAgentRuntime(dir string) (*tools.Workspace, *tools.Registry, func(), error) {
	ws := &tools.Workspace{Root: dir, AllowOutside: agentAllowOutside, Shell: cfg.Shell}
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
	return ws, roleTools(registry), cleanup, nil
}

// roleTools leaves out the tools that the active role does not allow, whatever
// else let them in.
func roleTools(reg *tools.Registry) *tools.Registry {
	var drop []string
	for _, t := range reg.List() {
		if !activeRole.AllowsTool(t.Name()) {
			drop = append(drop, t.Name())
		}
	}
	return reg.Without(drop...)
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
	a.Confirm, a.Review = plainApproval(reader, output)
	a.Audit = auditLogger()

	base := agentSystemPrompt(rt.full)

	// The first message of a run, or after /clear, carries the repository map.
	messages := []client.ChatMessage{{Role: "system", Content: base}}
	mapReady := false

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

	// Without --session the chat is saved by itself, after every turn.
	saved, saveFailed := newAgentConversation(), false
	persist := func() {
		if serr := saveAgentChat(saved, messages); serr != nil && !saveFailed {
			saveFailed = true
			_, _ = fmt.Fprintf(output, "Could not save this chat: %v\n", serr)
		}
	}
	listed := []Conversation(nil) // what the numbers of /resume stand for
	resume := func(which string) {
		if which == "" {
			dir, _ := os.Getwd()
			listed, err = agentConversations(dir)
			if err != nil {
				_, _ = fmt.Fprintf(output, "Error: %v\n", err)
			} else if len(listed) == 0 {
				_, _ = fmt.Fprintln(output, "No saved agent chats yet.")
			}
			listed = listed[:min(len(listed), 20)]
			for i, c := range listed {
				_, _ = fmt.Fprintf(output, "  %2d  %s  (%s)\n", i+1, cleanLine(c.Title), resumeHint(c, dir))
			}
			if len(listed) > 0 {
				_, _ = fmt.Fprintln(output, "Go on with one: /resume <number>")
			}
			return
		}
		if n, nerr := strconv.Atoi(which); nerr == nil && n >= 1 && n <= len(listed) {
			which = listed[n-1].ID
		}
		conv, notices, rerr := loadAgentConversation(which, base)
		if rerr != nil {
			_, _ = fmt.Fprintf(output, "Error: %v\n", rerr)
			return
		}
		saved, messages = conv, slices.Clone(conv.Messages)
		havePlan, mapReady = false, false
		_, _ = fmt.Fprintf(output, "Continuing: %s\n", cleanLine(conv.Title))
		for _, n := range notices {
			_, _ = fmt.Fprintln(output, clean(n))
		}
	}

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
	if resumeFlag {
		resume("")
	}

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
			messages = []client.ChatMessage{{Role: "system", Content: base}}
			havePlan = false
			mapReady = false
			saved = newAgentConversation() // the old one stays saved
			_, _ = fmt.Fprintln(output, "Chat history cleared.")
			send = false
		case input == "/tools":
			for _, t := range a.Registry.List() {
				_, _ = fmt.Fprintf(output, "  %-16s %s\n", t.Name(), t.Description())
			}
			send = false
		case input == "/resume" || strings.HasPrefix(input, "/resume "):
			resume(strings.TrimSpace(strings.TrimPrefix(input, "/resume")))
			send = false
		case input == "/undo":
			printUndoList(output, cpMgr)
			send = false
		case input == "/help":
			_, _ = fmt.Fprintln(output, "Commands: exit · /clear · /resume · /tools · /undo · /plan · /help")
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
		// Inline @file/@url references like the other commands: only in what
		// somebody typed, not in piped lines.
		if !stdinStatFunc() {
			if expanded, eerr := expandReferences(input); eerr == nil {
				input = expanded
			}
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
		history := messages
		if !mapReady {
			history = rt.withProjectContext(ctx, messages)
		}
		updated, out, rerr := a.RunTurn(ctx, history)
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
				mapReady = true
				persist()
				_, _ = fmt.Fprintln(output)
				continue
			}
			if kept, ok := agent.KeepUnfinished(updated, rerr); ok {
				messages = kept
				mapReady = true
				persist()
			} else {
				messages = messages[:len(messages)-1] // nothing happened
			}
			_, _ = fmt.Fprintln(output)
			continue
		}
		messages = updated
		mapReady = true
		persist()
		if planMode {
			var notice string
			notice, havePlan = planTurnNotice(rawInput, out)
			_, _ = fmt.Fprintln(output, notice)
		} else if rawInput == planRunPrompt {
			havePlan = false // carried out; a failed run can be repeated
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
			_, _ = fmt.Fprint(w, shellrun.Display(e.Token))
		case agent.EventCompacted:
			_, _ = fmt.Fprintf(w, "\033[2m↻ context compacted: about %s → %s tokens\033[0m\n", formatThousands(int64(e.TokensBefore)), formatThousands(int64(e.TokensAfter)))
		case agent.EventNotice:
			_, _ = fmt.Fprintf(w, "\n\033[2m%s\033[0m\n", shellrun.Display(e.Token))
		case agent.EventToolRequested:
			produced = true
			if e.Agent != "" {
				// Subagent calls are indented under the main agent's line.
				_, _ = fmt.Fprintf(w, "\033[96m  ↳ %s %s\033[0m\n", cleanLine(e.Tool), cleanLine(e.Args))
			} else {
				_, _ = fmt.Fprintf(w, "\033[96m→ %s %s\033[0m\n", cleanLine(e.Tool), cleanLine(e.Args))
			}
		case agent.EventToolResult:
			if e.Declined {
				_, _ = fmt.Fprint(w, "  (declined by user)\n")
			} else if e.Err != nil {
				// A hook blocked the call; show its reason next to the line.
				if msg := e.Err.Error(); isHookBlock(msg) {
					_, _ = fmt.Fprintf(w, "  (%s)\n", shellrun.Display(msg))
				}
			}
		case agent.EventError:
			if e.Code != "" {
				_, _ = fmt.Fprintf(w, "\nError [%s]: %s\n", e.Code, shellrun.Display(fmt.Sprint(e.Err)))
			} else {
				_, _ = fmt.Fprintf(w, "\nError: %s\n", shellrun.Display(fmt.Sprint(e.Err)))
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
