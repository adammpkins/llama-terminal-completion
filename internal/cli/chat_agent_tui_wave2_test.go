package cli

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/plans"
)

// say types text, sends it and pumps the event loop until the turn is over.
// A command such as /plan starts no turn, so then it returns at once.
func say(t *testing.T, m agentChatModel, text string) agentChatModel {
	t.Helper()
	m.textarea.SetValue(text)
	mi, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mi.(agentChatModel)
	for i := 0; m.running && i < 200; i++ {
		mi, _ = m.Update(waitForAgentMsg(m.events)())
		m = mi.(agentChatModel)
	}
	if m.running {
		t.Fatal("the turn never ended")
	}
	return m
}

// driveTUI runs the real runAgenticChatTUI with script in place of a terminal.
func driveTUI(t *testing.T, script func(m agentChatModel) agentChatModel) {
	t.Helper()
	old := runTUIProgramFunc
	t.Cleanup(func() { runTUIProgramFunc = old })
	runTUIProgramFunc = func(m tea.Model) (tea.Model, error) {
		mi, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		return script(mi.(agentChatModel)), nil
	}
	if err := runAgenticChatTUI(); err != nil {
		t.Fatal(err)
	}
}

func TestTUISavesTheSession(t *testing.T) {
	agentSandbox(t, answer("FIRST-ANSWER"), answer("SECOND-ANSWER"))
	sessionName = "keep"
	t.Cleanup(func() { sessionName = "" })
	for _, text := range []string{"one", "two"} {
		driveTUI(t, func(m agentChatModel) agentChatModel { return say(t, m, text) })
	}
	sess, err := loadSessionFull("keep")
	if err != nil || sess == nil {
		t.Fatalf("session %v, %v", sess, err)
	}
	var all strings.Builder
	for _, m := range sess.Messages {
		all.WriteString(m.Role + ":" + m.Content + "\n")
	}
	for _, want := range []string{"user:one", "FIRST-ANSWER", "user:two", "SECOND-ANSWER"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("saved session lacks %q", want)
		}
	}
	if n := strings.Count(all.String(), "system:"); n != 1 {
		t.Errorf("%d system messages, want 1", n)
	}
}

func TestTUIPlanMode(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("the plan"), answer("built"))
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m = say(t, m, "/plan")
		if !strings.Contains(strings.ToLower(screenText(m)), "plan mode") {
			t.Errorf("the screen must show plan mode:\n%s", screenText(m))
		}
		if m.textarea.Value() != "" {
			t.Error("/plan must leave an empty input box")
		}
		m = say(t, m, "add a flag")
		m = say(t, m, "/plan run")
		if strings.Contains(strings.ToLower(screenText(m)), "plan mode") {
			t.Error("plan mode must end when the plan runs")
		}
		return m
	})
	if len(*bodies) != 2 {
		t.Fatalf("%d requests, want 2", len(*bodies))
	}
	if strings.Contains((*bodies)[0], `"write_file"`) || !strings.Contains((*bodies)[1], `"write_file"`) || !strings.Contains((*bodies)[1], "the plan") {
		t.Error("/plan must be read-only and /plan run must continue with every tool and the plan")
	}
	if saved, _ := plans.List(); len(saved) != 1 || saved[0].Body != "the plan" || saved[0].Task != "add a flag" {
		t.Errorf("plans = %+v", saved)
	}
}

func TestTUIFailedTurnIsClosed(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("no_such_tool", `{}`), toolCall("no_such_tool", `{}`), toolCall("no_such_tool", `{}`), answer("fine"))
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m = say(t, m, "BAD-TURN")
		if m.err == nil || !strings.Contains(screenText(m), "no_such_tool") {
			t.Errorf("the failure must be visible, err = %v", m.err)
		}
		m = say(t, m, "again")
		if m.err != nil {
			t.Errorf("the old error is still shown after a good turn: %v", m.err)
		}
		return m
	})
	if !strings.Contains((*bodies)[3], `{"role":"assistant","content":"[This turn ended before the task was finished: `) {
		t.Error("the failed turn must be closed by an answer: two user messages in a row break some servers")
	}
}

func TestTUIShowsNewEvents(t *testing.T) {
	m := newTestTUIModel()
	for _, e := range []agent.Event{
		{Kind: agent.EventCompacted, TokensBefore: 12000, TokensAfter: 4000},
		{Kind: agent.EventToolRequested, Tool: "grep", Agent: "subagent"},
		{Kind: agent.EventToolResult, Tool: "write_file", Err: errors.New("blocked by hook guard: no")},
		{Kind: agent.EventToolRequested, Tool: "read_file"},
	} {
		mi, _ := m.Update(agentEventMsg{ev: e})
		m = mi.(agentChatModel)
	}
	if len(m.entries) != 4 {
		t.Fatalf("%d entries, want 4:\n%s", len(m.entries), m.transcriptText())
	}
	drawn := func(i int) string { return stripped(m.entries[i].draw(defaultTheme, 80)) }
	for i, want := range []string{"12,000", "↳", "blocked by hook guard: no", "read_file"} {
		if !strings.Contains(drawn(i), want) {
			t.Errorf("entry %d = %q, want %q in it", i, drawn(i), want)
		}
	}
	if strings.Contains(drawn(3), "↳") {
		t.Error("only subagent calls are marked")
	}
}

func TestTUIFooterCountsTokens(t *testing.T) {
	m := newTestTUIModel()
	if strings.Contains(screenText(m), "tokens") {
		t.Error("no token count before a server reported one")
	}
	for range 2 {
		e := agent.Event{Kind: agent.EventDone}
		e.Usage.PromptTokens, e.Usage.CompletionTokens, e.Usage.TotalTokens = 6000, 500, 6500
		mi, _ := m.Update(agentEventMsg{ev: e})
		m = mi.(agentChatModel)
	}
	if !strings.Contains(screenText(m), "13,000 tokens used") {
		t.Errorf("the status line must show the session's 13,000 tokens:\n%s", screenText(m))
	}
}

func TestTUIQuitMidTurnSavesOnlyAnsweredQuestions(t *testing.T) {
	agentSandbox(t, answer("FIRST"), answer("late"))
	sessionName = "cut"
	t.Cleanup(func() { sessionName = "" })
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m = say(t, m, "one")
		m.textarea.SetValue("two")
		mi, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = mi.(agentChatModel)
		for { // let the worker finish, but quit before the screen hears of it
			if _, done := waitForAgentMsg(m.events)().(agentTurnDoneMsg); done {
				return m
			}
		}
	})
	sess, err := loadSessionFull("cut")
	if err != nil || sess == nil {
		t.Fatalf("session %v, %v", sess, err)
	}
	if last := sess.Messages[len(sess.Messages)-1]; last.Role != "assistant" || last.Content != "FIRST" {
		t.Errorf("last saved message = %+v", last)
	}
}

// Whatever happens, the screen must fit the window: a terminal cuts off what
// does not, starting with the title.
func TestTUIFitsTheWindow(t *testing.T) {
	long := strings.Repeat("word ", 60) + "THE-END"
	for _, size := range [][2]int{{110, 40}, {80, 24}, {50, 24}} {
		m := newTestTUIModel()
		m.model = "local.qwen3.8-27b"
		mi, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = mi.(agentChatModel)
		check := func(state string, wants ...string) {
			t.Helper()
			v := screenText(m)
			if w, h := lipgloss.Width(v), lipgloss.Height(v); w > size[0] || h > size[1] {
				t.Errorf("%v %s: the screen is %dx%d", size, state, w, h)
			}
			for _, want := range append(wants, "LlamaTerm") {
				if !strings.Contains(v, want) {
					t.Errorf("%v %s: %q is not on the screen:\n%s", size, state, want, v)
				}
			}
		}
		check("empty")
		for range 30 {
			m.appendBlock("block")
		}
		m.appendBlock(long)
		m.refresh()
		check("long line", "THE-END", "Enter to send")
		m.running = true
		check("running", "THE-END", "Working")
		mi, _ = m.Update(agentConfirmMsg{action: "edit_file", detail: "FIRST-LINE\n" + strings.Repeat("- old\n", 60) + "LAST-LINE"})
		m = mi.(agentChatModel)
		check("tall approval", "LAST-LINE", "y = approve")
		for range 30 {
			mi, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
			m = mi.(agentChatModel)
			if strings.Contains(screenText(m), "FIRST-LINE") {
				break
			}
		}
		check("scrolled up", "FIRST-LINE", "y = approve")
	}
}

func TestTUITypingDoesNotScroll(t *testing.T) {
	m := newTestTUIModel()
	for range 60 {
		m.appendBlock("block")
	}
	m.refresh()
	for _, r := range "bukd f" {
		mi, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = mi.(agentChatModel)
	}
	if !m.viewport.AtBottom() {
		t.Error("typing letters scrolled the transcript")
	}
}
