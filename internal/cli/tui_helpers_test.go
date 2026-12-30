package cli

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// screenText is what a model shows, without colours.
func screenText(m tea.Model) string {
	switch m := m.(type) {
	case agentChatModel:
		return ansi.Strip(m.View().Content)
	case chatModel:
		return ansi.Strip(m.View().Content)
	}
	return ""
}

// transcriptText is the whole transcript at 80 columns, without colours.
func (m agentChatModel) transcriptText() string {
	out, _ := drawTranscript(defaultTheme, m.entries, 80)
	return ansi.Strip(out)
}

func stripped(s string) string { return ansi.Strip(s) }
