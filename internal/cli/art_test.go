package cli

import (
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	artLlama = "*%%=:::::::+%%%%%--=---=--+%%%%#-:::::::=%%*"
	artName  = "|_____ |_____ |     |"
)

func TestWelcomeArt(t *testing.T) {
	for _, c := range []struct {
		width, height int
		llama, name   bool
	}{
		{120, 40, true, true},
		{69, 29, true, true},
		{120, 28, false, true},
		{69, 3, false, true},
		{68, 40, false, false},
		{120, 2, false, false},
	} {
		got := ansi.Strip(welcomeArt(c.width, c.height))
		if strings.Contains(got, artLlama) != c.llama || strings.Contains(got, artName) != c.name {
			t.Errorf("%dx%d: want llama %v, name %v:\n%s", c.width, c.height, c.llama, c.name, got)
		}
		if got != "" && (lipgloss.Width(got) > c.width || lipgloss.Height(got) > c.height) {
			t.Errorf("%dx%d: the art is %dx%d", c.width, c.height, lipgloss.Width(got), lipgloss.Height(got))
		}
	}
}

func TestChatScreensOpenWithTheLlama(t *testing.T) {
	oldCfg := cfg
	t.Cleanup(func() { cfg = oldCfg })
	cfg = &config.Config{Model: "test"}
	size := tea.WindowSizeMsg{Width: 110, Height: 50}

	mi, _ := newTestTUIModel().Update(size)
	agentic := mi.(agentChatModel)
	if v := ansi.Strip(agentic.View().Content); !strings.Contains(v, artLlama) || !strings.Contains(v, artName) || lipgloss.Height(v) > size.Height {
		t.Errorf("agentic chat, %d rows:\n%s", lipgloss.Height(v), v)
	}
	agentic.appendBlock("hello")
	agentic.refresh()
	if v := ansi.Strip(agentic.View().Content); strings.Contains(v, artName) {
		t.Errorf("the llama stays after the first message:\n%s", v)
	}

	mi, _ = newChatModel(nil).Update(size)
	chat := mi.(chatModel)
	if v := ansi.Strip(chat.View().Content); !strings.Contains(v, artLlama) || !strings.Contains(v, artName) {
		t.Errorf("chat:\n%s", v)
	}
	chat.messages = append(chat.messages, chatMessage{Role: "user", Content: "hello"})
	chat.updateViewport()
	if v := ansi.Strip(chat.View().Content); strings.Contains(v, artName) {
		t.Errorf("the llama stays after the first message:\n%s", v)
	}
}
