package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

func TestKeepUnfinished(t *testing.T) {
	q := client.ChatMessage{Role: "user", Content: "q"}
	call := client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{{ID: "1"}}}
	done := client.ChatMessage{Role: "tool", ToolCallID: "1", Content: "wrote a.txt"}
	for name, tc := range map[string]struct {
		in   []client.ChatMessage
		want int // 0: nothing to keep
	}{
		"only the question": {[]client.ChatMessage{{Role: "system"}, q}, 0},
		"work":              {[]client.ChatMessage{q, call, done}, 4},
		"work and a nudge": {[]client.ChatMessage{q, call, done, {Role: "assistant"}, {Role: "user", Content: continueNudge},
			{Role: "assistant", Content: "x"}, {Role: "user", Content: fmt.Sprintf(textCallNudge, "grep")}}, 7},
		"only a nudge": {[]client.ChatMessage{q, {Role: "assistant"}, {Role: "user", Content: continueNudge}}, 0},
	} {
		got, ok := KeepUnfinished(tc.in, errors.New("no network"))
		if ok != (tc.want > 0) || ok && (len(got) != tc.want || !strings.Contains(got[len(got)-1].Content, "no network")) {
			t.Errorf("%s: %v %+v", name, ok, got)
		}
	}
	if got, _ := KeepUnfinished([]client.ChatMessage{q, call, done}, context.Canceled); !strings.Contains(got[3].Content, "user stopped") {
		t.Errorf("%+v", got[3])
	}
}
