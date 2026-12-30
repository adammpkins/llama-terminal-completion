package cli

import (
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
)

func TestUndoInTheChatListsTheNewestCheckpoints(t *testing.T) {
	agentSandbox(t)
	m := newTestTUIModel()
	m.cpMgr = checkpoint.NewManager(t.TempDir(), "")
	for range undoShown + 3 {
		if _, err := m.cpMgr.Capture(); err != nil {
			t.Fatal(err)
		}
	}
	m.handleUndo("/undo")
	text := m.entries[len(m.entries)-1].text
	if !strings.Contains(text, "turn 13 ") || strings.Contains(text, "turn 3 ") || !strings.Contains(text, "3 older") {
		t.Errorf("listed:\n%s", text)
	}
}
