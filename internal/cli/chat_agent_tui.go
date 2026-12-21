package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// This is the Bubble Tea frontend for the agentic chat. It is one of two
// frontends over the same evented agent core (the other is the plain REPL in
// chat_agent.go). The agent runs in a worker goroutine and communicates with
// the UI exclusively through channels:
//
//	worker → UI : agentEventMsg / agentConfirmMsg / agentTurnDoneMsg (events chan)
//	UI → worker : a bool on the decision chan (answers a confirmation)
//
// Crucially, a confirmation blocks the *worker*, not the UI: the agent's
// Confirm callback sends an agentConfirmMsg and then blocks on <-decision while
// the Bubble Tea event loop stays responsive.

// Messages flowing from the worker goroutine into the Bubble Tea program.
type agentEventMsg struct{ ev agent.Event }
type agentConfirmMsg struct{ action, detail string }
type agentTurnDoneMsg struct {
	messages []client.ChatMessage
	err      error
}

// toolLineStyle styles the "→ tool" activity lines.
var toolLineStyle = lipgloss.NewStyle().Foreground(secondaryColor)

// todoStyle styles the task-list status strip.
var todoStyle = lipgloss.NewStyle().Foreground(secondaryColor)

// todoRow is one entry of the agent's current task list, shown in the strip.
type todoRow struct {
	content string
	status  string
}

type agentChatModel struct {
	ag        *agent.Agent
	model     string
	messages  []client.ChatMessage
	toolCount int
	todos     []todoRow // last accepted task list from todo_write

	// Checkpoint tracking: each turn is pre-snapshotted; non-mutating turns
	// are discarded after completion.
	cpMgr   *checkpoint.Manager
	cpTurn  int
	turnMut bool

	events   chan tea.Msg
	decision chan bool

	viewport viewport.Model
	textarea textarea.Model
	spinner  spinner.Model
	width    int
	height   int

	blocks []string // finalized transcript blocks
	// stream is the in-progress assistant text. It is a plain string (not a
	// strings.Builder) because Bubble Tea copies the model by value each Update,
	// and a strings.Builder panics when copied after use.
	stream string
	// turnProduced tracks whether the current turn emitted any visible output,
	// so an empty turn (common with reasoning models that exhaust the token
	// budget) can be surfaced instead of leaving a blank screen.
	turnProduced  bool
	running       bool
	awaitConfirm  bool
	confirmAction string
	confirmDetail string
	err           error
	ready         bool
}

// handleUndo processes the /undo command in the TUI, listing checkpoints or
// showing a restore help message. Actual restore is done via the CLI
// (`lt undo restore <turn>`) since it modifies the filesystem.
func (m *agentChatModel) handleUndo(input string) {
	parts := strings.Fields(input)
	if len(parts) < 2 || parts[1] == "list" {
		if m.cpMgr == nil {
			m.appendBlock(errorMsgStyle.Render("Checkpoints are not available in this context."))
			return
		}
		cps, err := m.cpMgr.List()
		if err != nil {
			m.appendBlock(errorMsgStyle.Render(fmt.Sprintf("Error listing checkpoints: %v", err)))
			return
		}
		if len(cps) == 0 {
			m.appendBlock(helpStyle.Render("No checkpoints yet. Mutating turns are snapshotted automatically."))
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Checkpoints (session %q):\n", m.cpMgr.SessionID)
		for _, c := range cps {
			fmt.Fprintf(&b, "  turn %d  %s  %s\n", c.Turn, c.Timestamp.Format("2006-01-02 15:04"), c.Ref[:min(12, len(c.Ref))])
		}
		b.WriteString("\nRun `lt undo restore <turn>` (or 'last') to restore.")
		m.appendBlock(helpStyle.Render(b.String()))
	} else {
		m.appendBlock(helpStyle.Render(fmt.Sprintf("To restore to turn %s: quit the session and run:\n  lt undo restore %s", parts[1], parts[1])))
	}
	m.textarea.Reset()
}

// waitForAgentMsg returns a command that blocks until the next worker message.
// Exactly one of these is kept outstanding at any time (each handler re-issues
// it), so there is a single reader of the channel.
func waitForAgentMsg(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m agentChatModel) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.spinner.Tick, waitForAgentMsg(m.events))
}

func (m agentChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Confirmation modal intercepts input without touching the worker's
		// liveness — we just answer the decision channel.
		if m.awaitConfirm {
			switch msg.String() {
			case "y", "Y":
				m.decision <- true
				m.awaitConfirm = false
			case "ctrl+c":
				m.decision <- false
				return m, tea.Quit
			default:
				m.decision <- false
				m.awaitConfirm = false
			}
			return m, nil
		}

		switch msg.Type {
		case tea.KeyCtrlC:
			return m, tea.Quit
		case tea.KeyEnter:
			if m.running {
				return m, nil
			}
			input := strings.TrimSpace(m.textarea.Value())
			if input == "" {
				return m, nil
			}
			if input == "exit" || input == "quit" {
				return m, tea.Quit
			}
			if expanded, err := expandReferences(input); err == nil {
				input = expanded
			}
			if strings.HasPrefix(input, "/undo") {
				m.handleUndo(input)
				m.refresh()
				return m, tea.Batch(cmds...)
			}
			m.appendBlock(userStyle.Render(" You ") + "\n" + userMsgStyle.Render(input))
			m.messages = append(m.messages, client.ChatMessage{Role: "user", Content: input})
			m.textarea.Reset()
			m.running = true
			m.startTurn()
			m.refresh()
			cmds = append(cmds, m.spinner.Tick)
			return m, tea.Batch(cmds...)
		}

	case agentEventMsg:
		m.handleEvent(msg.ev)
		m.refresh()
		return m, waitForAgentMsg(m.events)

	case agentConfirmMsg:
		m.flushStream()
		m.awaitConfirm = true
		m.confirmAction = msg.action
		m.confirmDetail = msg.detail
		m.refresh()
		return m, waitForAgentMsg(m.events)

	case agentTurnDoneMsg:
		m.flushStream()
		m.running = false
		if msg.err != nil {
			m.err = msg.err
		} else {
			m.messages = msg.messages
		}
		// Checkpoint post-turn: keep if mutating (and prune to retention),
		// delete the pre-turn snapshot if the turn was non-mutating.
		if m.cpMgr != nil && m.cpTurn > 0 {
			if m.turnMut {
				_ = m.cpMgr.Prune(checkpoint.MaxRetention)
			} else {
				_ = m.cpMgr.Delete(m.cpTurn)
			}
			m.cpTurn = 0
		}
		m.refresh()
		return m, waitForAgentMsg(m.events)

	case spinner.TickMsg:
		if m.running {
			var c tea.Cmd
			m.spinner, c = m.spinner.Update(msg)
			cmds = append(cmds, c)
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if !m.ready {
			m.viewport = viewport.New(msg.Width-4, m.viewportHeight())
			m.ready = true
		} else {
			m.viewport.Width = msg.Width - 4
			m.viewport.Height = m.viewportHeight()
		}
		m.textarea.SetWidth(msg.Width - 4)
		m.refresh()
	}

	var tiCmd, vpCmd tea.Cmd
	if !m.awaitConfirm {
		m.textarea, tiCmd = m.textarea.Update(msg)
	}
	m.viewport, vpCmd = m.viewport.Update(msg)
	cmds = append(cmds, tiCmd, vpCmd)
	return m, tea.Batch(cmds...)
}

// startTurn launches the agent for the current message history in a goroutine.
// It does not issue a new waitForAgentMsg — exactly one is already outstanding.
func (m *agentChatModel) startTurn() {
	history := make([]client.ChatMessage, len(m.messages))
	copy(history, m.messages)

	// Pre-turn checkpoint (best-effort). turnMut tracks whether any mutating
	// tool was invoked; maybeKeep decides after the turn completes.
	m.turnMut = false
	m.cpTurn = 0
	if m.cpMgr != nil {
		if cp, _ := m.cpMgr.Capture(); cp != nil {
			m.cpTurn = cp.Turn
		}
	}

	go func() {
		updated, _, err := m.ag.RunTurn(context.Background(), history)
		m.events <- agentTurnDoneMsg{messages: updated, err: err}
	}()
}

func (m *agentChatModel) handleEvent(e agent.Event) {
	switch e.Kind {
	case agent.EventStarted:
		m.turnProduced = false
	case agent.EventToken:
		if strings.TrimSpace(e.Token) != "" {
			m.turnProduced = true
		}
		m.stream += e.Token
	case agent.EventToolRequested:
		m.turnProduced = true
		m.flushStream()
		m.toolCount++
		m.appendBlock(toolLineStyle.Render(fmt.Sprintf("→ %s %s", e.Tool, e.Args)))
		// Track mutation for checkpoint management.
		if m.cpMgr != nil && m.cpTurn > 0 {
			if tool, ok := m.ag.Registry.Get(e.Tool); ok && tool.Risk() >= tools.RiskWrite {
				m.turnMut = true
			}
		}
	case agent.EventToolResult:
		if e.Declined {
			m.appendBlock(helpStyle.Render("  (declined)"))
		}
		if rows, ok := parseTodoEvent(e); ok {
			m.todos = rows
		}
	case agent.EventError:
		m.flushStream()
		m.err = e.Err
		if e.Code != "" {
			m.appendBlock(errorMsgStyle.Render(fmt.Sprintf("✗ failure [%s]", e.Code)))
		}
	case agent.EventDone:
		m.flushStream()
		if e.Code != "" {
			m.appendBlock(errorMsgStyle.Render(fmt.Sprintf("⚠ finished with failure [%s]", e.Code)))
		} else if !m.turnProduced {
			m.appendBlock(helpStyle.Render("(no response — the model returned nothing. Try a higher --max-tokens or a non-reasoning model.)"))
		}
	}
}

// viewportHeight returns the viewport height for the current terminal size,
// reserving one line for the task strip when a todo list is visible.
func (m agentChatModel) viewportHeight() int {
	h := m.height - 10
	if len(m.todos) > 0 {
		h--
	}
	if h < 3 {
		h = 3
	}
	return h
}

// parseTodoEvent extracts the task list from a successful todo_write result.
// The arguments are validated the same way the tool does, so a declined or
// rejected call never overwrites the displayed list.
func parseTodoEvent(e agent.Event) ([]todoRow, bool) {
	if e.Tool != "todo_write" || e.Declined || e.Err != nil || len(e.RawArgs) == 0 {
		return nil, false
	}
	var a struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(e.RawArgs, &a); err != nil || len(a.Todos) == 0 {
		return nil, false
	}
	rows := make([]todoRow, 0, len(a.Todos))
	for _, td := range a.Todos {
		if strings.TrimSpace(td.Content) == "" {
			return nil, false
		}
		switch td.Status {
		case "pending", "in_progress", "completed":
		default:
			return nil, false
		}
		rows = append(rows, todoRow{content: td.Content, status: td.Status})
	}
	return rows, true
}

// todoStrip renders the agent's current task list as a compact status line.
func (m agentChatModel) todoStrip() string {
	if len(m.todos) == 0 {
		return ""
	}
	done := 0
	parts := make([]string, 0, len(m.todos))
	for _, td := range m.todos {
		mark := "○"
		switch td.status {
		case "completed":
			mark = "✓"
			done++
		case "in_progress":
			mark = "→"
		}
		parts = append(parts, mark+" "+td.content)
	}
	return todoStyle.Render(fmt.Sprintf("Tasks %d/%d: ", done, len(m.todos)) + strings.Join(parts, "  "))
}

// flushStream finalizes any in-progress assistant text into a rendered block.
func (m *agentChatModel) flushStream() {
	text := strings.TrimSpace(m.stream)
	m.stream = ""
	if text == "" {
		return
	}
	m.appendBlock(assistantStyle.Render(" Assistant ") + "\n" + strings.TrimRight(renderMarkdown(text), "\n"))
}

func (m *agentChatModel) appendBlock(b string) {
	m.blocks = append(m.blocks, b)
}

// refresh rebuilds the viewport content from finalized blocks plus any
// streaming text, and scrolls to the bottom.
func (m *agentChatModel) refresh() {
	if !m.ready {
		return
	}
	if m.viewport.Height != m.viewportHeight() {
		m.viewport.Height = m.viewportHeight()
	}
	var b strings.Builder
	b.WriteString(strings.Join(m.blocks, "\n\n"))
	if live := m.stream; strings.TrimSpace(live) != "" {
		if len(m.blocks) > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(assistantStyle.Render(" Assistant ") + "\n" + live)
	}
	m.viewport.SetContent(b.String())
	m.viewport.GotoBottom()
}

func (m agentChatModel) View() string {
	if !m.ready {
		return "Starting agentic chat..."
	}
	var b strings.Builder
	header := headerStyle.Render("🦙 LlamaTerm Agentic Chat")
	status := statusStyle.Render(fmt.Sprintf("Model: %s • Tools: %d", m.model, m.toolCount))
	b.WriteString(header + "  " + status + "\n\n")
	b.WriteString(m.viewport.View() + "\n")

	if s := m.todoStrip(); s != "" {
		b.WriteString(s + "\n")
	}

	if m.err != nil {
		b.WriteString(errorMsgStyle.Render("Error: "+m.err.Error()) + "\n")
	}

	switch {
	case m.awaitConfirm:
		warn := ""
		if m.confirmAction == "run_command" && shellrun.IsDangerous(m.confirmDetail) {
			warn = "  " + errorMsgStyle.Render("⚠ dangerous")
		}
		b.WriteString(inputStyle.Render(fmt.Sprintf("Run %s?  %s%s", modelSelectorStyle.Render(m.confirmAction), m.confirmDetail, warn)) + "\n")
		b.WriteString(helpStyle.Render("y = approve • any other key = decline"))
	case m.running:
		b.WriteString(m.spinner.View() + " Working...\n")
		b.WriteString(helpStyle.Render("Ctrl+C to quit"))
	default:
		b.WriteString(inputStyle.Render(m.textarea.View()) + "\n")
		b.WriteString(helpStyle.Render("Enter to send • /undo · 'exit' or Ctrl+C to quit"))
	}
	return appStyle.Render(b.String())
}

// runAgenticChatTUI is the Bubble Tea frontend entry point for `lt chat --agent`
// in a TTY.
func runAgenticChatTUI() error {
	ws, registry, cleanup, err := buildAgentRuntime()
	if err != nil {
		return err
	}
	defer cleanup()
	_ = ws

	events := make(chan tea.Msg, 256)
	decision := make(chan bool, 1)

	apiClient := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)
	sys := agent.DefaultSystemPrompt
	if s := activeRoleSystem(); s != "" {
		sys = s
	}

	// Load session history if --session was given.
	var initialMessages []client.ChatMessage
	if sessionName != "" {
		sess, lerr := loadSessionFull(sessionName)
		if lerr != nil {
			return lerr
		}
		if sess != nil {
			if notice := sessionMismatchNotice(sess.Model, cfg.Model); notice != "" {
				fmt.Println(notice)
			}
			initialMessages = ensureSystemMessage(sys, sess.Messages)
		} else {
			initialMessages = []client.ChatMessage{{Role: "system", Content: sys}}
		}
	} else {
		initialMessages = []client.ChatMessage{{Role: "system", Content: sys}}
	}

	confirm := agent.ConfirmFunc(nil)
	if !agentYes && cfg.ConfirmCommands {
		confirm = func(action, detail string) (bool, error) {
			events <- agentConfirmMsg{action: action, detail: detail}
			return <-decision, nil
		}
	}

	ag := &agent.Agent{
		Client:        apiClient,
		Registry:      registry,
		MaxIterations: agentMaxIter,
		MaxTokens:     cfg.MaxTokens,
		Temperature:   cfg.Temperature,
		Emit:          func(e agent.Event) { events <- agentEventMsg{ev: e} },
		Confirm:       confirm,
		Audit:         auditLogger(),
		Stream:        cfg.Stream,
	}

	ta := textarea.New()
	ta.Placeholder = "Ask the agent to do something..."
	ta.Focus()
	ta.ShowLineNumbers = false
	ta.SetHeight(2)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(primaryColor)

	// Checkpoint manager — each mutating turn is snapshotted so users can undo.
	cpMgr, _ := newCheckpointManager()

	m := agentChatModel{
		ag:       ag,
		model:    cfg.Model,
		messages: initialMessages,
		events:   events,
		decision: decision,
		textarea: ta,
		spinner:  sp,
		cpMgr:    cpMgr,
	}

	// Render any loaded session messages into the viewport so the user can
	// see the conversation history before continuing.
	for _, msg := range initialMessages {
		switch msg.Role {
		case "system":
			continue
		case "user":
			m.appendBlock(userStyle.Render(" You ") + "\n" + userMsgStyle.Render(msg.Content))
		case "assistant":
			m.appendBlock(assistantStyle.Render(" Assistant ") + "\n" + strings.TrimRight(renderMarkdown(msg.Content), "\n"))
		}
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err = p.Run()

	// Persist session state on exit.
	if sessionName != "" && err == nil {
		if serr := saveSession(sessionName, cfg.Model, m.messages); serr != nil {
			return serr
		}
	}
	return err
}
