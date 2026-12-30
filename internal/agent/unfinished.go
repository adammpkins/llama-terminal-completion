package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// KeepUnfinished returns the history of a turn that ended with err in a form
// that a conversation can go on from: the work done so far, and a last message
// saying why it stopped. It reports false when the model had done nothing yet,
// so that only the question is left.
func KeepUnfinished(messages []client.ChatMessage, err error) ([]client.ChatMessage, bool) {
	textNudge, _, _ := strings.Cut(textCallNudge, "%s")
	n := len(messages)
	for n > 0 {
		m := messages[n-1]
		nudge := m.Role == "user" && (m.Content == continueNudge ||
			strings.HasPrefix(m.Content, textNudge) && strings.HasSuffix(m.Content, "if you need no tool."))
		empty := m.Role == "assistant" && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) == ""
		if !nudge && !empty {
			break
		}
		n--
	}
	if n == 0 || messages[n-1].Role == "user" || messages[n-1].Role == "system" {
		return messages, false
	}
	why := "it failed: "
	if errors.Is(err, context.Canceled) {
		why = "the user stopped it"
	} else if err != nil {
		why += err.Error()
	}
	kept := append([]client.ChatMessage(nil), messages[:n]...)
	return append(kept, client.ChatMessage{
		Role:    "assistant",
		Content: "[This turn ended before the task was finished: " + why + "]",
	}), true
}
