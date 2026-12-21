package cli

import (
	"fmt"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// apiMessagesToDisplay converts API-level ChatMessages into TUI display
// chatMessages. System messages are omitted from display — the TUI renders its
// own system/notice lines.
func apiMessagesToDisplay(msgs []client.ChatMessage) []chatMessage {
	out := make([]chatMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		out = append(out, chatMessage{Role: m.Role, Content: m.Content})
	}
	return out
}

// ensureSystemMessage guarantees that msgs begins with a system message. If the
// first message is already a system message, msgs is returned unchanged.
// Otherwise sys is prepended.
func ensureSystemMessage(sys string, msgs []client.ChatMessage) []client.ChatMessage {
	if len(msgs) > 0 && msgs[0].Role == "system" {
		return msgs
	}
	return append([]client.ChatMessage{{Role: "system", Content: sys}}, msgs...)
}

// sessionMismatchNotice builds the one-line notice shown when a session was
// last used with a different model than the one currently configured. It
// returns "" when there is no mismatch (so callers can test before printing).
func sessionMismatchNotice(sessionModel, currentModel string) string {
	if sessionModel == "" || sessionModel == currentModel {
		return ""
	}
	return fmt.Sprintf("⚠️  Session was last used with model %q, now using %q", sessionModel, currentModel)
}
