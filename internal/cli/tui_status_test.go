package cli

import (
	"bytes"
	"image/png"
	"os"
	"regexp"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// sentBy runs a command that ends at once and collects what it writes raw.
func sentBy(cmd tea.Cmd) string {
	if cmd == nil {
		return ""
	}
	switch msg := cmd().(type) {
	case tea.RawMsg:
		s, _ := msg.Msg.(string)
		return s
	case tea.BatchMsg:
		out := ""
		for _, c := range msg {
			out += sentBy(c)
		}
		return out
	}
	return ""
}

type fakeChat struct{ state string }

func (f fakeChat) Init() tea.Cmd  { return nil }
func (f fakeChat) View() tea.View { return tea.NewView("") }
func (f fakeChat) status() string { return f.state }
func (f fakeChat) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if s, ok := msg.(string); ok {
		f.state = s
	}
	return f, nil
}

func TestStatusIsSentWhenItChanges(t *testing.T) {
	var m tea.Model = withStatus{fakeChat{statusIdle}, statusIdle}
	if got, want := sentBy(m.Init()), "\x1b]7501;state=idle:app=lt\x1b\\"; got != want {
		t.Fatalf("at the start: %q, want %q", got, want)
	}
	for _, step := range []struct{ state, want string }{
		{statusWorking, "\x1b]7501;state=working:app=lt\x1b\\"},
		{statusWorking, ""},
		{statusBlocked, "\x1b]7501;state=blocked:kind=permission:app=lt\x1b\\"},
		{statusIdle, "\x1b]7501;state=idle:app=lt\x1b\\"},
	} {
		var cmd tea.Cmd
		m, cmd = m.Update(step.state)
		if got := sentBy(cmd); got != step.want {
			t.Errorf("%s: sent %q, want %q", step.state, got, step.want)
		}
	}
}

func TestChatsSayWhatTheyAreDoing(t *testing.T) {
	for _, c := range []struct {
		m    statusModel
		want string
	}{
		{agentChatModel{}, statusIdle},
		{agentChatModel{running: true}, statusWorking},
		{agentChatModel{running: true, awaitConfirm: true}, statusBlocked},
		{chatModel{}, statusIdle},
		{chatModel{loading: true}, statusWorking},
	} {
		if got := c.m.status(); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestStatusIsNotSentWhereItCouldShow(t *testing.T) {
	for term, want := range map[string]bool{"dumb": false, "linux": false, "xterm-256color": true, "": true} {
		t.Setenv("TERM", term)
		if got := reportsStatus(); got != want {
			t.Errorf("TERM=%q: %v, want %v", term, got, want)
		}
	}
}

// The icon has to keep its place, its name and its limits, and the releases
// have to carry it: a terminal looks for share next to the bin folder.
func TestIconIsWhereTerminalsLook(t *testing.T) {
	data, err := os.ReadFile("../../share/icons/hicolor/128x128/apps/lt.png")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 512*1024 {
		t.Errorf("the icon has %d bytes, at most 512 KB are shown", len(data))
	}
	img, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Width != 128 || img.Height != 128 {
		t.Errorf("the icon is %d x %d, want 128 x 128", img.Width, img.Height)
	}
	rel, err := os.ReadFile("../../.goreleaser.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`(?m)^    binary: bin/lt\r?$`, `(?m)^      - share/icons/\*\*/\*\r?$`} {
		if !regexp.MustCompile(want).Match(rel) {
			t.Errorf(".goreleaser.yml has no line %s", want)
		}
	}
}
