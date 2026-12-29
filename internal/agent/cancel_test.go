package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

func TestCancelEndsAWaitingRequest(t *testing.T) {
	for _, stream := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			cancel()
			<-release
		}))
		a := &Agent{Client: client.NewClient(srv.URL, "", "m"), Registry: tools.NewRegistry(), Stream: stream}
		start := time.Now()
		history, _, err := a.RunTurn(ctx, []client.ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "q"}})
		if !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
			t.Errorf("stream=%v: err = %v after %v", stream, err, time.Since(start))
		}
		if len(history) != 2 {
			t.Errorf("stream=%v: history = %+v", stream, history)
		}
		close(release)
		srv.Close()
	}
}

func TestAnswerOpenCalls(t *testing.T) {
	call := func(id string) client.ToolCall { return client.ToolCall{ID: id} }
	got := answerOpenCalls([]client.ChatMessage{
		{Role: "user", Content: "q"},
		{Role: "assistant", ToolCalls: []client.ToolCall{call("1"), call("2"), call("3")}},
		{Role: "tool", ToolCallID: "1", Content: "done"},
	})
	if len(got) != 5 || got[3].ToolCallID != "2" || got[4].ToolCallID != "3" || got[4].Role != "tool" || got[4].Content != notRun {
		t.Errorf("got %+v", got)
	}
	whole := []client.ChatMessage{{Role: "user", Content: "q"}, {Role: "assistant", Content: "a"}}
	if got := answerOpenCalls(whole); len(got) != 2 {
		t.Errorf("a finished conversation became %+v", got)
	}
	if got := answerOpenCalls(nil); len(got) != 0 {
		t.Errorf("nothing became %+v", got)
	}
}

func TestDirChoosesTheInstructions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("RULE-OF-THE-FOLDER"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if got := (&Agent{Dir: dir}).withInstructions("sys"); !strings.Contains(got, "RULE-OF-THE-FOLDER") {
		t.Errorf("got %q", got)
	}
	if got := (&Agent{}).withInstructions("sys"); strings.Contains(got, "RULE-OF-THE-FOLDER") {
		t.Errorf("another folder's rules: %q", got)
	}
}
