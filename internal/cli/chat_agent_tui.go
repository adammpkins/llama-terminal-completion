package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/charmbracelet/x/ansi"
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

// agentReviewMsg asks about a change to one file. The answer goes to reply,
// one entry per hunk; nil declines.
type agentReviewMsg struct {
	action, detail string
	hunks          []hunks.Hunk
	reply          chan<- []bool
}
type agentTurnDoneMsg struct {
	messages []client.ChatMessage
	final    string
	err      error
}

// runTUIProgramFunc runs the Bubble Tea program. Tests swap in a scripted
// stand-in for the terminal; the model it returns is the one whose state is
// saved, so a quit mid-turn saves the messages from before that turn.
var runTUIProgramFunc = func(m tea.Model) (tea.Model, error) {
	if s, ok := m.(statusModel); ok {
		return runChatProgram(s)
	}
	return tea.NewProgram(m).Run()
}

// todoRow is one entry of the agent's current task list, shown in the strip.
type todoRow struct {
	content string
	status  string
}

type agentChatModel struct {
	ag        *agent.Agent
	rt        *agentRuntime
	model     string
	messages  []client.ChatMessage
	toolCount int
	todos     []todoRow // last accepted task list from todo_write

	// mapReady is set once a turn of this run has succeeded; until then a turn
	// adds or refreshes the repository map.
	mapReady bool

	// Plan mode: read-only tools while on. havePlan marks that a planning
	// answer arrived in this chat, so /plan run can carry it out.
	planMode    bool
	havePlan    bool
	turnIsPlan  bool   // the running turn is a planning turn
	pendingTask string // what the running turn was asked, references included
	typed       string // the same as the user typed it

	// Checkpointing: each turn's emitter snapshots lazily, just before the
	// turn's first mutating tool. baseEmit keeps the model's original Emit so
	// every turn wraps it fresh instead of wrapping a wrapper.
	cpMgr    *checkpoint.Manager
	baseEmit func(agent.Event)

	// saved is the conversation this chat is kept in; nil saves nothing.
	saved      *Conversation
	saveFailed bool

	events   chan tea.Msg
	decision chan bool

	ui       tuiShared
	viewport viewport.Model
	textarea textarea.Model
	width    int
	height   int

	// The transcript: what happened, drawn for the width and the theme when
	// the screen is built. spots are the pictures in it; welcomeSpot is the
	// mark on the welcome screen.
	entries     []*entry
	spots       []imageSpot
	welcomeSpot *imageSpot
	pending     []*entry // tool calls without a result yet
	turnShown   []string // pictures shown in the running turn, by path

	// shown is how much of stream is on the screen; the rest follows in the
	// next frames. dirty marks a stream that changed since it was painted.
	shown int
	dirty bool

	turnStart time.Time
	stop      context.CancelFunc // ends the running turn; nil once used
	activity  string             // what the agent is doing, for the working pane

	// How full the model's window is, as the server counted last.
	ctxTokens, ctxWindow int
	// stream is the in-progress assistant text. It is a plain string (not a
	// strings.Builder) because Bubble Tea copies the model by value each Update,
	// and a strings.Builder panics when copied after use.
	stream string
	// tokenTotal is the sum of the EventDone usage over the whole session; the
	// status line shows it once a server has reported any.
	tokenTotal int
	// turnProduced tracks whether the current turn emitted any visible output,
	// so an empty turn (common with reasoning models that exhaust the token
	// budget) can be surfaced instead of leaving a blank screen.
	turnProduced bool
	running      bool
	awaitConfirm bool
	// change and changeReply are set while the question is about a file change;
	// reviewing means it is being answered hunk by hunk.
	change        *hunkChoice
	changeReply   chan<- []bool
	reviewing     bool
	confirmAction string
	confirmDetail string
	confirmDanger bool // the command matches a dangerous pattern
	err           error
	ready         bool
}

// note adds a quiet remark to the transcript; fail one about a problem.
func (m *agentChatModel) note(text string) {
	m.entries = append(m.entries, &entry{kind: entryNote, text: clean(text)})
}

func (m *agentChatModel) fail(text string) {
	m.entries = append(m.entries, &entry{kind: entryFailure, text: clean(text)})
}

// undoShown is how many checkpoints /undo lists: the newest have to be on the
// screen.
const undoShown = 10

// handleUndo processes the /undo command in the TUI, listing checkpoints or
// showing a restore help message. Actual restore is done via the CLI
// (`lt undo restore <turn>`) since it modifies the filesystem.
func (m *agentChatModel) handleUndo(input string) {
	parts := strings.Fields(input)
	if len(parts) < 2 || parts[1] == "list" {
		if m.cpMgr == nil {
			m.fail("Checkpoints are not available in this context.")
			return
		}
		cps, err := m.cpMgr.List()
		if err != nil {
			m.fail(fmt.Sprintf("Error listing checkpoints: %v", err))
			return
		}
		if len(cps) == 0 {
			m.note("No checkpoints yet. Mutating turns are snapshotted automatically.")
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Checkpoints (session %q):\n", m.cpMgr.SessionID)
		for _, c := range cps[:min(len(cps), undoShown)] { // newest first
			fmt.Fprintf(&b, "  turn %d  %s  %s\n", c.Turn, c.Timestamp.Format("2006-01-02 15:04"), c.Ref[:min(12, len(c.Ref))])
		}
		if more := len(cps) - undoShown; more > 0 {
			fmt.Fprintf(&b, "  and %d older ones: lt undo\n", more)
		}
		b.WriteString("\nRun `" + undoCommand("<turn>") + "` (or 'last') to restore.")
		m.note(b.String())
	} else {
		m.note(fmt.Sprintf("To restore to turn %s: quit the session and run:\n  %s", parts[1], undoCommand(parts[1])))
	}
	m.textarea.Reset()
}

// agentCommands are the commands of the agentic chat, for /help and the
// palette.
func (m *agentChatModel) agentCommands() []paletteItem {
	items := []paletteItem{}
	if m.planMode {
		items = append(items, paletteItem{"Leave plan mode", "/plan off", "/plan off"})
	} else {
		items = append(items, paletteItem{"Plan first: read only, change nothing", "/plan", "/plan"})
	}
	if m.havePlan {
		items = append(items, paletteItem{"Carry out the plan", "/plan run", "/plan run"})
	}
	return append(items,
		paletteItem{"Clear the conversation", "/clear", "/clear"},
		paletteItem{"Resume a saved chat", "/resume", "/resume"},
		paletteItem{"List the tools", "/tools", "/tools"},
		paletteItem{"Checkpoints: what can be undone", "/undo", "/undo"},
		paletteItem{"Show the llama", "/llama", "/llama"},
		paletteItem{"Help: keys and commands", "/help", "/help"},
		paletteItem{"Quit", "exit", "exit"},
	)
}

// helpText is the answer to /help: the commands, then the keys.
func helpText(th *theme, commands [][2]string, keys [][2]string) string {
	var b strings.Builder
	row := func(name, about string) {
		b.WriteString("\n  " + th.strong.Render(fmt.Sprintf("%-12s", name)) + " " + th.mutedS.Render(about))
	}
	b.WriteString(th.strong.Render("Commands"))
	for _, c := range commands {
		row(c[0], c[1])
	}
	b.WriteString("\n\n" + th.strong.Render("Keys"))
	for _, k := range keys {
		row(k[0], k[1])
	}
	return b.String()
}

// handleLocal answers /clear, /tools, /llama and /help, as the line chat does,
// and reports whether input was one of them.
func (m *agentChatModel) handleLocal(input string) bool {
	th := m.ui.theme()
	switch input {
	case "/clear":
		m.messages = m.messages[:1] // the system message
		m.havePlan, m.mapReady = false, false
		m.entries, m.todos, m.err = nil, nil, nil
		m.ctxTokens = 0
		if m.saved != nil {
			m.saved = newAgentConversation() // the old one stays saved
		}
	case "/tools":
		var b strings.Builder
		for _, t := range m.ag.Registry.List() {
			about, _, _ := strings.Cut(t.Description(), "\n")
			b.WriteString(th.toolName.Render(fmt.Sprintf("%-16s", t.Name())) + " " + th.mutedS.Render(clean(about)) + "\n")
		}
		m.appendBlock(strings.TrimSpace(b.String()))
	case "/llama":
		m.entries = append(m.entries, &entry{kind: entryArt})
	case "/help":
		m.appendBlock(helpText(th, [][2]string{
			{"/plan", "plan first: the agent reads, and changes nothing"},
			{"/plan run", "carry out the plan"},
			{"/plan off", "leave plan mode"},
			{"/clear", "start over with an empty conversation"},
			{"/tools", "list the tools"},
			{"/resume", "go on with a saved chat"},
			{"/undo", "list the checkpoints of this session"},
			{"/llama", "show the llama"},
			{"/help", "this help"},
			{"exit", "leave (also quit, Ctrl+C)"},
		}, [][2]string{
			{"Enter", "send"},
			{"Ctrl+J", "new line"},
			{"Ctrl+K", "commands"},
			{"Esc", "stop the agent while it works (also Ctrl+C)"},
			{"PgUp PgDn", "scroll (also the arrow keys)"},
			{"@file", "attach a file; a picture is shown"},
		}))
	default:
		return false
	}
	return true
}

// handlePlan processes /plan, /plan off and /plan run. It returns the text to
// send when the command starts a turn (/plan run with a plan); otherwise the
// bool is false and no turn starts. The screen is the feedback for toggling:
// it shows "plan mode" while it is on.
func (m *agentChatModel) handlePlan(input string) (string, bool) {
	m.textarea.Reset()
	rest := strings.TrimSpace(strings.TrimPrefix(input, "/plan"))
	switch rest {
	case "":
		m.planMode = true
		m.rt.setPlanMode(m.ag, true)
	case "off":
		m.planMode = false
		m.rt.setPlanMode(m.ag, false)
	case "run":
		if !m.havePlan {
			m.note("No plan yet. Use /plan and describe the task first.")
			return "", false
		}
		// End plan mode and carry the plan out.
		m.planMode = false
		m.rt.setPlanMode(m.ag, false)
		return planRunPrompt, true
	default:
		m.note("Usage: /plan · /plan off · /plan run")
	}
	return "", false
}

// askApproval puts the question about a call on the screen.
func (m *agentChatModel) askApproval(action, detail string) {
	m.flushStream()
	m.awaitConfirm = true
	m.confirmAction = action
	m.confirmDanger = action == "run_command" && shellrun.IsDangerous(detail)
	detail = shellrun.Visible(detail)
	m.confirmDetail = detail
	if lipgloss.Height(ansi.Wrap(detail, m.innerWidth()-4, "")) > m.height/3 {
		// Too tall for the pane below: everything that is being approved
		// must be readable, so it goes where it can be scrolled.
		m.entries = append(m.entries, &entry{kind: entryDetail, tool: action, text: detail})
		m.confirmDetail = "the call shown above (PgUp/PgDn to scroll)"
	}
	m.refresh()
	m.viewport.GotoBottom()
}

// decide answers the waiting worker for the whole call and ends the question.
func (m *agentChatModel) decide(ok bool) {
	if m.change == nil {
		m.decision <- ok
	} else {
		if ok {
			m.change.answer("a")
		} else {
			m.change.answer("q")
		}
		m.sendChange()
	}
	m.awaitConfirm = false
}

// sendChange hands the answers about a file change to the worker.
func (m *agentChatModel) sendChange() {
	m.changeReply <- m.change.accept
	m.change, m.changeReply = nil, nil
	m.reviewing, m.awaitConfirm = false, false
}

// showHunk adds the hunk to decide next to the transcript, where a long one
// can be scrolled.
func (m *agentChatModel) showHunk() {
	i := m.change.next()
	m.entries = append(m.entries, &entry{kind: entryHunk, hunk: m.change.hs[i], n: i + 1, total: len(m.change.hs)})
	m.refresh()
	m.viewport.GotoBottom()
}

// answerHunk takes one key during a review. Keys without a meaning are
// ignored: a slip must neither keep nor refuse a change.
func (m *agentChatModel) answerHunk(key string) {
	if !m.change.answer(key) {
		return
	}
	if m.change.next() >= 0 {
		m.showHunk()
		return
	}
	m.sendChange()
}

// waitForAgentMsg returns a command that blocks until the next worker message.
// Exactly one of these is kept outstanding at any time (each handler re-issues
// it), so there is a single reader of the channel.
func waitForAgentMsg(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m agentChatModel) Init() tea.Cmd {
	return tea.Batch(m.ui.init(), waitForAgentMsg(m.events))
}

// submit takes what the user sent: a command, or a message for the agent. It
// reports whether the program ends.
func (m *agentChatModel) submit(input string) (tea.Cmd, bool) {
	if input == "" || m.running {
		return nil, false
	}
	if input == "exit" || input == "quit" {
		return nil, true
	}
	if m.handleLocal(input) {
		m.textarea.Reset()
		m.refresh()
		m.viewport.GotoBottom()
		return nil, false
	}
	if input == "/resume" || strings.HasPrefix(input, "/resume ") {
		m.resume(strings.TrimSpace(strings.TrimPrefix(input, "/resume")))
		m.textarea.Reset()
		m.refresh()
		m.viewport.GotoBottom()
		return nil, false
	}
	if strings.HasPrefix(input, "/undo") {
		m.handleUndo(input)
		m.refresh()
		m.viewport.GotoBottom()
		return nil, false
	}
	if input == "/plan" || strings.HasPrefix(input, "/plan ") {
		next, ok := m.handlePlan(input)
		if !ok {
			m.refresh()
			return nil, false
		}
		input = next // /plan run: carry the plan out
	}
	typed := input
	input, notices := expandNoted(input)
	m.err = nil // a new turn clears the previous error
	m.entries = append(m.entries, &entry{kind: entryUser, text: typed})
	if n := len(input) - len(typed); n > 0 {
		m.note(fmt.Sprintf("  with %s characters of referenced content", formatThousands(int64(n))))
	}
	for _, n := range notices {
		m.note("  " + n)
	}
	var cmds []tea.Cmd
	m.turnShown = nil
	for _, path := range imageReferences(typed) {
		cmds = append(cmds, m.showImage(path, path))
	}
	sent := input
	if m.planMode {
		sent = planModePrompt + "\n" + input
	}
	m.messages = append(m.messages, client.ChatMessage{Role: "user", Content: sent})
	m.textarea.Reset()
	m.running = true
	m.turnIsPlan = m.planMode
	m.pendingTask, m.typed = input, typed
	m.turnStart, m.activity = time.Now(), "waiting for the model"
	m.ui.now = m.turnStart
	m.startTurn()
	m.refresh()
	m.viewport.GotoBottom()
	cmds = append(cmds, m.ui.startFrames())
	return tea.Batch(cmds...), false
}

// showImage adds a picture to the transcript and returns the command that
// loads it. Without pictures (switched off, or a terminal with too few
// colours) nothing is added.
func (m *agentChatModel) showImage(label, path string) tea.Cmd {
	if m.ui.images.off || len(m.turnShown) >= maxImagesPerTurn || slices.Contains(m.turnShown, filepath.Clean(path)) {
		return nil // also when the agent reads what the user has just named
	}
	m.turnShown = append(m.turnShown[:len(m.turnShown):len(m.turnShown)], filepath.Clean(path))
	im := &shownImage{label: cleanLine(label), note: "loading"}
	m.entries = append(m.entries, &entry{kind: entryImage, img: im})
	return loadImageCmd(im, path)
}

func (m agentChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		// Confirmation modal intercepts input without touching the worker's
		// liveness — we just answer the decision channel.
		if key := msg.String(); m.awaitConfirm && (key == "pgup" || key == "pgdown") {
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		}
		if m.awaitConfirm {
			key := msg.String()
			switch {
			case key == "ctrl+c":
				m.decide(false)
				m.stopTurn()
				m.refresh()
				return m, nil
			case m.reviewing:
				m.answerHunk(key)
			case m.change != nil && (key == "r" || key == "R"):
				m.reviewing = true
				m.showHunk()
			case key == "y" || key == "Y":
				m.decide(true)
			case key == "n" || key == "N" || key == "esc":
				m.decide(false)
			}
			// Any other key does nothing: a stray one, such as Enter, must
			// not answer for the user.
			m.refresh()
			return m, nil
		}

		if m.ui.palette != nil {
			run, closed := m.ui.palette.key(msg)
			if closed {
				m.ui.palette = nil
			}
			if run == "" {
				return m, nil
			}
			cmd, quit := m.submit(run)
			if quit {
				return m, tea.Quit
			}
			return m, cmd
		}

		switch msg.String() {
		case "ctrl+c", "esc":
			// The first press ends the work, the next one the chat.
			if m.stopTurn() || msg.String() == "esc" {
				return m, nil
			}
			return m, tea.Quit
		case "ctrl+k":
			if !m.running {
				m.ui.palette = &palette{items: m.agentCommands()}
			}
			return m, nil
		case "enter":
			cmd, quit := m.submit(strings.TrimSpace(m.textarea.Value()))
			if quit {
				return m, tea.Quit
			}
			return m, cmd
		}

	case agentEventMsg:
		cmd := m.handleEvent(msg.ev)
		if msg.ev.Kind != agent.EventToken || !m.ui.ticking {
			// Text that streams in is painted by the frames, not by every
			// token: a fast model sends hundreds a second.
			m.shown = len(m.stream)
			m.refresh()
		}
		return m, tea.Batch(cmd, waitForAgentMsg(m.events))

	case agentConfirmMsg:
		m.askApproval(msg.action, msg.detail)
		return m, tea.Batch(waitForAgentMsg(m.events), m.ui.notifyCmd("LlamaTerm", "Approval needed: "+cleanLine(msg.action)))

	case agentReviewMsg:
		m.change, m.changeReply = &hunkChoice{hs: msg.hunks}, msg.reply
		m.askApproval(msg.action, msg.detail)
		return m, tea.Batch(waitForAgentMsg(m.events), m.ui.notifyCmd("LlamaTerm", "Approval needed: "+cleanLine(msg.action)))

	case agentTurnDoneMsg:
		m.flushStream()
		m.running = false
		for _, e := range m.pending {
			// The turn ended under a call: it did not finish.
			e.state, e.out = toolFailed, ""
		}
		m.pending = nil
		wasPlan := m.turnIsPlan
		m.turnIsPlan, m.stop = false, nil
		if msg.err != nil {
			m.err = msg.err
			if errors.Is(msg.err, context.Canceled) {
				m.err = nil
				m.note("Stopped.")
			}
			var fe *agent.FailureError
			if errors.As(msg.err, &fe) && fe.Code == agent.FailureRetriesExhausted && strings.TrimSpace(msg.final) != "" {
				// A retries-exhausted fallback produced a real answer: keep it
				// in history rather than dropping the turn.
				m.messages = msg.messages
				m.mapReady = true
				m.persist()
			} else if kept, ok := agent.KeepUnfinished(msg.messages, msg.err); ok {
				// Files may have changed: the model must know what it did.
				m.messages = kept
				m.mapReady = true
				m.persist()
			} else {
				// Nothing happened: the question goes back into the input.
				m.messages = m.messages[:len(m.messages)-1]
				if m.textarea.Value() == "" && m.typed != "" {
					m.textarea.SetValue(m.typed)
				}
			}
		} else {
			m.messages = msg.messages
			m.mapReady = true
			m.persist()
			if wasPlan {
				var notice string
				notice, m.havePlan = planTurnNotice(m.pendingTask, msg.final)
				m.note(notice)
			} else if m.pendingTask == planRunPrompt {
				m.havePlan = false // carried out; a failed run can be repeated
			}
		}
		// The turn's checkpoint emitter pruned to retention when it finished
		// in the worker goroutine; nothing to do here.
		m.refresh()
		return m, tea.Batch(waitForAgentMsg(m.events), m.ui.notifyCmd("LlamaTerm", "The agent is done"))

	case frameMsg:
		before := m.shown
		if m.ui.motion {
			m.shown = revealTo(m.stream, m.shown)
		} else {
			m.shown = len(m.stream)
		}
		welcoming := !m.ui.welcome.IsZero()
		cmd := m.ui.frame(msg, m.running || m.shown < len(m.stream))
		if m.dirty || m.shown != before || welcoming {
			m.dirty = m.shown < len(m.stream)
			m.refresh()
		}
		return m, cmd

	case imageLoadedMsg:
		msg.apply()
		m.refresh()
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if !m.ready {
			m.viewport = viewport.New(viewport.WithWidth(m.innerWidth()), viewport.WithHeight(3))
			m.viewport.KeyMap = scrollKeys
			m.ready = true
		}
		m.viewport.SetWidth(m.innerWidth())
		// The pane around the input takes 4 columns: edge and space.
		m.textarea.SetWidth(m.innerWidth() - 4)
		m.refresh()

	default:
		if m.ui.terminalSaid(msg) {
			styleTextarea(&m.textarea, m.ui.theme())
			m.refresh()
			return m, nil
		}
	}

	var tiCmd, vpCmd tea.Cmd
	if !m.awaitConfirm && !m.running {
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
	needMap := !m.mapReady && m.rt != nil

	// Wrap the model's original Emit with a fresh checkpoint emitter for this
	// turn (never wrap a wrapper). It snapshots lazily, just before the first
	// mutating tool, so the worker's Emit calls flow through it. The emitter
	// always gets the runtime's FULL registry: subagent writes must be seen
	// even while plan mode swaps the agent to its read-only copy.
	if m.baseEmit == nil {
		m.baseEmit = m.ag.Emit
	}
	registry := m.ag.Registry
	if m.rt != nil {
		registry = m.rt.full
	}
	tr := newCheckpointEmitter(m.baseEmit, registry, m.cpMgr)
	m.ag.Emit = tr.emit
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel

	// The worker gets its own values: the screen goes on changing m.
	rt, ag, events := m.rt, m.ag, m.events
	go func() {
		defer cancel()
		if needMap {
			// Building the map can take up to 3 seconds; do it here, in the
			// worker, so the screen never freezes.
			history = rt.withProjectContext(ctx, history)
		}
		updated, final, err := ag.RunTurn(ctx, history)
		tr.finish()
		events <- agentTurnDoneMsg{messages: updated, final: final, err: err}
	}()
}

// stopTurn ends the running turn and reports whether there was one to end.
func (m *agentChatModel) stopTurn() bool {
	if !m.running || m.stop == nil {
		return false
	}
	m.stop()
	m.stop = nil
	m.activity = "stopping"
	return true
}

// finishTurn waits a moment for a turn that the user left the chat in, so that
// what it did is saved too.
func (m *agentChatModel) finishTurn(wait time.Duration) {
	m.stopTurn()
	timeout := time.After(wait)
	for m.running {
		select {
		case msg := <-m.events:
			switch msg := msg.(type) {
			case agentConfirmMsg:
				m.decision <- false
			case agentReviewMsg:
				msg.reply <- make([]bool, len(msg.hunks))
			case agentTurnDoneMsg:
				next, _ := m.Update(msg)
				*m = next.(agentChatModel)
			}
		case <-timeout:
			m.messages = m.messages[:len(m.messages)-1] // no answer to its question
			return
		}
	}
}

// handleEvent takes one event of the agent. The command, if any, loads a
// picture the agent has read.
func (m *agentChatModel) handleEvent(e agent.Event) tea.Cmd {
	switch e.Kind {
	case agent.EventStarted:
		m.turnProduced = false
	case agent.EventToken:
		if strings.TrimSpace(e.Token) != "" {
			m.turnProduced = true
			m.activity = "writing"
		}
		m.stream += e.Token
		m.dirty = true
	case agent.EventCompacted:
		m.note(fmt.Sprintf("↻ context compacted: about %s → %s tokens",
			formatThousands(int64(e.TokensBefore)), formatThousands(int64(e.TokensAfter))))
	case agent.EventNotice:
		m.flushStream()
		m.note(e.Token)
	case agent.EventToolRequested:
		m.turnProduced = true
		m.flushStream()
		m.toolCount++
		call := &entry{
			kind: entryTool, tool: cleanLine(e.Tool), args: toolArgs(e.RawArgs, e.Args),
			sub: e.Agent != "", started: time.Now(),
		}
		m.entries = append(m.entries, call)
		m.pending = append(m.pending, call)
		m.activity = call.tool
	case agent.EventToolResult:
		call := m.takePending(e)
		hookBlock := e.Err != nil && isHookBlock(e.Err.Error())
		switch {
		case call == nil && hookBlock:
			// A hook blocked a call that was never announced; show its reason.
			m.fail("(" + e.Err.Error() + ")")
		case call == nil:
		case e.Declined:
			call.state = toolDeclined
		case e.Err != nil:
			call.state = toolFailed
			if hookBlock {
				call.note = clean(e.Err.Error())
			} else {
				call.reason = cleanLine(e.Err.Error())
			}
		default:
			call.state = toolDone
		}
		if call != nil {
			call.took, call.out = time.Since(call.started), ""
		}
		m.activity = "thinking"
		if rows, ok := parseTodoEvent(e); ok {
			m.todos = rows
		}
		if path, ok := readImagePath(e); ok {
			full := path
			if !filepath.IsAbs(full) && m.rt != nil {
				full = filepath.Join(m.rt.dir, full)
			}
			return m.showImage(path, full)
		}
	case agent.EventError:
		m.flushStream()
		m.err = e.Err
		if e.Code != "" {
			text := fmt.Sprintf("failure [%s]", e.Code)
			if e.Err != nil {
				text += ": " + shellrun.Display(strings.TrimPrefix(e.Err.Error(), string(e.Code)+": "))
			}
			m.fail(text)
		}
	case agent.EventDone:
		m.flushStream()
		m.tokenTotal += e.Usage.TotalTokens
		if e.Agent == "" && e.ContextTokens > 0 {
			m.ctxTokens, m.ctxWindow = e.ContextTokens, e.ContextWindow
		}
		if e.Code != "" {
			m.fail(fmt.Sprintf("finished with failure [%s]", e.Code))
		} else if !m.turnProduced {
			m.note("(no response — the model returned nothing. Try a higher --max-tokens or a non-reasoning model.)")
		}
	}
	return nil
}

// takePending finds the announced call a result belongs to and takes it off
// the list of running ones. Calls of one agent finish in the order they began.
func (m *agentChatModel) takePending(e agent.Event) *entry {
	for i, call := range m.pending {
		if call.tool == cleanLine(e.Tool) && call.sub == (e.Agent != "") {
			m.pending = append(m.pending[:i:i], m.pending[i+1:]...)
			return call
		}
	}
	return nil
}

// readImagePath returns the path of a picture the agent has just read.
func readImagePath(e agent.Event) (string, bool) {
	if e.Tool != "read_file" || e.Declined || e.Err != nil || len(e.RawArgs) == 0 {
		return "", false
	}
	var a struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(e.RawArgs, &a) != nil || !isImagePath(a.Path) {
		return "", false
	}
	return a.Path, true
}

// scrollKeys moves the transcript. The viewport's own defaults include plain
// letters and the space bar, which would scroll it while the user types.
var scrollKeys = viewport.KeyMap{
	PageDown: key.NewBinding(key.WithKeys("pgdown")),
	PageUp:   key.NewBinding(key.WithKeys("pgup")),
	Up:       key.NewBinding(key.WithKeys("up")),
	Down:     key.NewBinding(key.WithKeys("down")),
}

// innerWidth is the room inside the screen's own margins.
func (m agentChatModel) innerWidth() int {
	return max(m.width-appStyle.GetHorizontalFrameSize(), 20)
}

// viewportHeight is what the header and the area below leave for the
// transcript.
func (m agentChatModel) viewportHeight() int {
	used := lipgloss.Height(m.headerView()) + lipgloss.Height(m.footerView())
	return max(m.height-used, 3)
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

// todoStrip renders the agent's current task list as a compact status line:
// what is done, what is being done, what comes next.
func (m agentChatModel) todoStrip() string {
	if len(m.todos) == 0 {
		return ""
	}
	th := m.ui.theme()
	done := 0
	parts := make([]string, 0, len(m.todos))
	for _, td := range m.todos {
		text := cleanLine(td.content)
		switch td.status {
		case "completed":
			done++
			parts = append(parts, th.okS.Render("✓")+" "+th.mutedS.Render(text))
		case "in_progress":
			parts = append(parts, th.promptS.Render("▸")+" "+th.strong.Render(text))
		default:
			parts = append(parts, th.faintS.Render("○")+" "+th.mutedS.Render(text))
		}
	}
	head := th.strong.Render(fmt.Sprintf("Tasks %d/%d", done, len(m.todos))) + " " + th.meter(done, len(m.todos), min(len(m.todos), 8))
	return flow(append([]string{head}, parts...), "  ", m.innerWidth())
}

// flushStream finalizes any in-progress assistant text into the transcript.
func (m *agentChatModel) flushStream() {
	text := strings.TrimSpace(m.stream)
	m.stream, m.shown, m.dirty = "", 0, false
	if text == "" {
		return
	}
	m.entries = append(m.entries, &entry{kind: entryAnswer, text: text})
}

// appendBlock adds text that is styled already.
func (m *agentChatModel) appendBlock(b string) {
	m.entries = append(m.entries, &entry{kind: entryRaw, text: b})
}

// refresh rebuilds the transcript from the entries plus any streaming text.
// It stays at the bottom when it was there, so reading further up is not
// interrupted by what arrives.
func (m *agentChatModel) refresh() {
	if !m.ready {
		return
	}
	atBottom := m.viewport.AtBottom()
	m.viewport.SetHeight(m.viewportHeight())
	m.spots, m.welcomeSpot = nil, nil
	width := m.viewport.Width()
	if len(m.entries) == 0 && m.stream == "" {
		hint := m.ui.theme().keyHints(width, [2]string{"Ctrl+K", "commands"}, [2]string{"/help", "keys"}, [2]string{"@file", "attach"})
		var art string
		art, m.welcomeSpot = m.ui.welcomeScreen(width, m.viewport.Height(), hint)
		m.viewport.SetContent(art)
		return
	}
	for _, e := range m.entries {
		if e.img != nil {
			e.img.sup = m.ui.images // what the terminal can show, as of now
		}
	}
	body, spots := drawTranscript(m.ui.theme(), m.entries, width)
	if live := m.stream[:min(m.shown, len(m.stream))]; strings.TrimSpace(live) != "" {
		if body != "" {
			body += "\n\n"
		}
		body += drawAnswer(m.ui.theme(), strings.TrimSpace(live), width, m.ui.motion)
	}
	m.viewport.SetContent(body)
	m.spots = spots
	if atBottom {
		m.viewport.GotoBottom()
	}
}

func (m agentChatModel) View() tea.View {
	content, cursor := m.screen()
	v := tea.NewView(content)
	v.AltScreen = true
	v.Cursor = cursor
	v.WindowTitle = "LlamaTerm · " + cleanLine(m.model)
	v.ReportFocus = m.ui.notify
	switch {
	case !m.ready:
	case m.awaitConfirm:
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarWarning, 100)
	case m.running:
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	if m.ready && m.ui.palette == nil && m.ui.images.shows() {
		vp := image.Rect(0, 0, m.viewport.Width(), m.viewport.Height()).
			Add(image.Pt(appStyle.GetPaddingLeft(), lipgloss.Height(m.headerView())))
		spots := m.spots
		if m.welcomeSpot != nil {
			spots = []imageSpot{*m.welcomeSpot}
		}
		v.Images = screenImages(spots, vp, m.viewport.YOffset())
	}
	return v
}

// screen is the whole screen as text, and where the cursor is.
func (m agentChatModel) screen() (string, *tea.Cursor) {
	if !m.ready {
		return "Starting agentic chat...", nil
	}
	// The area below grows and shrinks between refreshes (approval, tasks).
	atBottom := m.viewport.AtBottom()
	m.viewport.SetHeight(m.viewportHeight())
	if atBottom {
		m.viewport.GotoBottom()
	}
	header := m.headerView()
	footer, cursor := m.footer()
	out := appStyle.Render(header + "\n" + m.viewport.View() + "\n" + footer)
	if m.ui.palette != nil {
		return overlay(out, m.ui.palette.view(m.ui.theme(), m.width, m.height), m.width, m.height), nil
	}
	if cursor != nil {
		cursor.X += appStyle.GetPaddingLeft()
		cursor.Y += lipgloss.Height(header) + m.viewport.Height()
	}
	return out, cursor
}

// headerView is the top line: the name, the mode and the model, and on the
// right how full the model's window is and the tokens used so far.
func (m agentChatModel) headerView() string {
	th := m.ui.theme()
	parts := []string{th.mutedS.Render("agent"), cleanLine(m.model)}
	if m.planMode {
		parts = append(parts, th.chip.Render("plan mode"))
	}
	var figures []string
	if m.ctxWindow > 0 && m.ctxTokens > 0 {
		pct := min(m.ctxTokens*100/m.ctxWindow, 100)
		figures = append(figures, th.meter(m.ctxTokens, m.ctxWindow, 8)+" "+th.mutedS.Render(fmt.Sprintf("%d%% of the window", pct)))
	}
	if m.tokenTotal > 0 {
		figures = append(figures, th.mutedS.Render(formatThousands(int64(m.tokenTotal))+" tokens used"))
	}
	return m.ui.headerLine(m.innerWidth(), parts, strings.Join(figures, th.faintS.Render(" · ")))
}

// footerView is everything below the transcript: tasks, the last error, and
// the input pane, the working pane or the approval question.
func (m agentChatModel) footerView() string {
	s, _ := m.footer()
	return s
}

// footer is footerView with the place of the cursor, counted from the
// footer's first cell.
func (m agentChatModel) footer() (string, *tea.Cursor) {
	th := m.ui.theme()
	width := m.innerWidth()
	inner := width - 4
	var b strings.Builder
	var cursor *tea.Cursor
	if m.height >= 16 {
		b.WriteString("\n") // air between the transcript and what is below
	}
	if s := m.todoStrip(); s != "" {
		b.WriteString(clip(s, 3) + "\n")
	}
	if m.err != nil {
		b.WriteString(clip(th.dangerS.Render(ansi.Wrap("✗ Error: "+clean(m.err.Error()), width, "")), 4) + "\n")
	}
	switch {
	case m.reviewing:
		question := th.strong.Render(fmt.Sprintf("Keep change %d of %d", m.change.next()+1, len(m.change.hs))) +
			" in " + th.toolName.Render(cleanLine(m.confirmAction)) + "?"
		keys := flow([]string{th.strong.Render("y = keep"), th.strong.Render("n = refuse"),
			th.strong.Render("a = keep all the rest"), th.strong.Render("q = none")}, th.faintS.Render(" · "), inner)
		b.WriteString(th.pane(paneAsk, "Review", ansi.Wrap(question, inner, "")+"\n"+keys, width, nil) + "\n")
		b.WriteString(th.keyHints(width, [2]string{"PgUp/PgDn", "scroll"}, [2]string{"Ctrl+C", "stop"}))
	case m.awaitConfirm:
		kind, title := paneAsk, "Approval needed"
		var body strings.Builder
		body.WriteString(th.toolName.Render(cleanLine(m.confirmAction)) + "\n")
		body.WriteString(drawDiffText(th, m.confirmDetail, inner, m.confirmAction != "run_command"))
		if m.confirmDanger {
			kind, title = paneDanger, "Dangerous command"
			body.WriteString("\n" + ansi.Wrap(th.dangerS.Render("⚠ dangerous: this command can destroy data. Read it before you approve."), inner, ""))
		}
		keys := []string{th.strong.Render("y = approve")}
		if m.change != nil {
			keys = append(keys, th.strong.Render("r = review each change"))
		}
		keys = append(keys, th.strong.Render("n = decline"))
		body.WriteString("\n\n" + flow(keys, th.faintS.Render(" · "), inner))
		b.WriteString(th.pane(kind, title, body.String(), width, nil) + "\n")
		b.WriteString(th.keyHints(width, [2]string{"PgUp/PgDn", "scroll"}, [2]string{"Ctrl+C", "stop"}))
	case m.running:
		at := m.ui.now.Sub(m.turnStart)
		status := th.strong.Render("Working")
		took := th.faintS.Render(fmt.Sprintf("%ds", max(int(at.Seconds()), 0)))
		if room := inner - lipgloss.Width(status) - lipgloss.Width(took) - 5; m.activity != "" && room > 6 {
			status += th.faintS.Render(" · ") + th.mutedS.Render(ansi.Truncate(m.activity, room, "…"))
		}
		status += strings.Repeat(" ", max(inner-lipgloss.Width(status)-lipgloss.Width(took), 1)) + took
		light := func(n int) string { return th.travellingLight(n, at, m.ui.motion) }
		b.WriteString(th.pane(paneQuiet, "", status, width, light) + "\n")
		b.WriteString(th.keyHints(width, [2]string{"PgUp/PgDn", "scroll"}, [2]string{"Esc", "stop"}))
	default:
		kind, title := paneInput, ""
		if m.planMode {
			kind, title = panePlan, "plan mode: the agent reads, and changes nothing"
		}
		if c := m.textarea.Cursor(); c != nil {
			c.X += 2
			c.Y += strings.Count(b.String(), "\n") + 1
			cursor = c
		}
		b.WriteString(th.pane(kind, title, m.textarea.View(), width, nil) + "\n")
		hints := [][2]string{{"Enter", "to send"}, {"Ctrl+K", "commands"}}
		if m.havePlan {
			hints = append(hints, [2]string{"/plan run", "carry out the plan"})
		}
		hints = append(hints, [2]string{"Ctrl+J", "new line"}, [2]string{"PgUp/PgDn", "scroll"}, [2]string{"Ctrl+C", "quit"})
		b.WriteString(th.keyHints(width, hints...))
	}
	return b.String(), cursor
}

// clip keeps the first n lines of s and marks what is left out.
func clip(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + "…"
}

// newChatTextarea is the input of a full-screen chat: one line that grows
// with what is typed, the terminal's own cursor, and Enter left to the chat.
func newChatTextarea(placeholder string, th *theme) textarea.Model {
	ta := textarea.New()
	ta.Placeholder = placeholder
	ta.ShowLineNumbers = false
	ta.DynamicHeight = true
	ta.MinHeight, ta.MaxHeight = 1, 8
	ta.SetHeight(1)
	ta.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return "❯ "
		}
		return "  "
	})
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "shift+enter", "alt+enter"))
	ta.KeyMap.DeleteAfterCursor.SetEnabled(false) // Ctrl+K opens the commands
	ta.SetVirtualCursor(false)                    // the terminal blinks its own: no timer runs for it
	styleTextarea(&ta, th)
	ta.Focus()
	return ta
}

// styleTextarea gives the input the colours of the theme.
func styleTextarea(ta *textarea.Model, th *theme) {
	plain := lipgloss.NewStyle()
	st := textarea.DefaultStyles(th.dark)
	for _, state := range []*textarea.StyleState{&st.Focused, &st.Blurred} {
		state.Base, state.Text, state.CursorLine = plain, plain, plain
		state.Placeholder = th.faintS
		state.Prompt = th.promptS
		state.EndOfBuffer = plain
	}
	st.Cursor.Color = th.sky[3]
	ta.SetStyles(st)
}

// runAgenticChatTUI is the Bubble Tea frontend entry point for `lt chat --agent`
// in a TTY.
func runAgenticChatTUI() error {
	ctx := context.Background()
	rt, err := newAgentRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.cleanup()

	events := make(chan tea.Msg, 256)
	decision := make(chan bool, 1)

	base := agentSystemPrompt(rt.full)

	// Load session history if --session was given. A resumed conversation
	// keeps the system message it was started with.
	initialMessages := []client.ChatMessage{{Role: "system", Content: base}}
	if sessionName != "" {
		sess, lerr := loadSessionFull(sessionName)
		if lerr != nil {
			return lerr
		}
		if sess != nil {
			if notice := sessionMismatchNotice(sess.Model, cfg.Model); notice != "" {
				fmt.Println(notice)
			}
			if len(sess.Messages) > 0 {
				initialMessages = ensureSystemMessage(base, sess.Messages)
			}
		}
	}

	confirm, review := agent.ConfirmFunc(nil), agent.ReviewFunc(nil)
	if !agentYes && cfg.ConfirmCommands {
		confirm = func(action, detail string) (bool, error) {
			events <- agentConfirmMsg{action: action, detail: detail}
			return <-decision, nil
		}
		review = func(action, detail string, hs []hunks.Hunk) ([]bool, error) {
			reply := make(chan []bool, 1)
			events <- agentReviewMsg{action: action, detail: detail, hunks: hs, reply: reply}
			return <-reply, nil
		}
	}

	ag := rt.newAgent()
	ag.Emit = func(e agent.Event) { events <- agentEventMsg{ev: e} }
	ag.Confirm, ag.Review = confirm, review
	ag.Audit = auditLogger()

	// Checkpoint manager — each mutating turn is snapshotted so users can undo.
	cpMgr, _ := newCheckpointManager()

	ui := newTUIShared()
	m := agentChatModel{
		ag:       ag,
		rt:       rt,
		model:    cfg.Model,
		messages: initialMessages,
		events:   events,
		decision: decision,
		ui:       ui,
		textarea: newChatTextarea("Ask the agent to do something…", ui.theme()),
		cpMgr:    cpMgr,
		saved:    newAgentConversation(),
	}

	// Put any loaded session messages into the transcript so the user can
	// see the conversation history before continuing.
	m.entries = historyEntries(initialMessages)
	if resumeFlag {
		m.resume("")
	}

	final, perr := runTUIProgramFunc(m)

	// Persist session state on exit.
	fm, ok := final.(agentChatModel)
	if ok {
		fm.finishTurn(3 * time.Second)
	}
	if ok && sessionName != "" {
		if serr := saveSession(sessionName, cfg.Model, fm.messages); serr != nil {
			return serr
		}
	} else if ok && fm.saved != nil && fm.saved.ID != "" {
		fmt.Println(savedHint)
	}
	return perr
}
