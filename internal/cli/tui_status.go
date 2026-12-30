package cli

import (
	"io"
	"os"

	tea "charm.land/bubbletea/v2"
)

// A terminal with program icons finds the icon of lt by itself when lt runs on
// this computer: share/icons next to the bin folder. Over SSH it can't, so the
// chats send their name and what they are doing with the Program Status
// Protocol (OSC 7501). Terminals that don't know it ignore it.
const (
	statusIdle    = "idle"
	statusWorking = "working"
	statusBlocked = "blocked:kind=permission"
)

func statusReport(state string) string {
	return "\x1b]7501;state=" + state + ":app=lt\x1b\\"
}

const statusClear = "\x1b]7501;state=clear\x1b\\"

// reportsStatus is false where such a sequence could show up as text.
func reportsStatus() bool {
	switch os.Getenv("TERM") {
	case "dumb", "linux":
		return false
	}
	return true
}

// statusModel is a chat that can say what it is doing.
type statusModel interface {
	tea.Model
	status() string
}

// withStatus reports the state of a chat whenever it changes.
type withStatus struct {
	statusModel
	sent string
}

func (w withStatus) Init() tea.Cmd {
	return tea.Batch(w.statusModel.Init(), tea.Raw(statusReport(w.sent)))
}

func (w withStatus) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := w.statusModel.Update(msg)
	if m, ok := next.(statusModel); ok {
		w.statusModel = m
	}
	if now := w.status(); now != w.sent {
		w.sent = now
		cmd = tea.Batch(cmd, tea.Raw(statusReport(now)))
	}
	return w, cmd
}

// runChatProgram runs a chat on the terminal and returns it as it ended.
func runChatProgram(m statusModel) (tea.Model, error) {
	if !reportsStatus() {
		return tea.NewProgram(m).Run()
	}
	final, err := tea.NewProgram(withStatus{m, m.status()}).Run()
	_, _ = io.WriteString(os.Stdout, statusClear)
	if w, ok := final.(withStatus); ok {
		final = w.statusModel
	}
	return final, err
}

func (m agentChatModel) status() string {
	switch {
	case m.awaitConfirm:
		return statusBlocked
	case m.running:
		return statusWorking
	}
	return statusIdle
}

func (m chatModel) status() string {
	if m.loading {
		return statusWorking
	}
	return statusIdle
}
