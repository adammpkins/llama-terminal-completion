package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

// cutServer answers every request with half an answer.
func cutServer(t *testing.T, text string) {
	t.Helper()
	old := cfg
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"stream":true`) {
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"`+text+`"},"finish_reason":"length"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`+text+`"},"finish_reason":"length"}]}`)
	}))
	t.Cleanup(func() { srv.Close(); cfg = old })
	setupTestConfig(srv.URL)
}

func TestHalfAnAnswerIsAnError(t *testing.T) {
	for _, stream := range []bool{true, false} {
		cutServer(t, "half")
		cfg.Stream = stream
		if err := askModel("q", ""); err == nil || !strings.Contains(err.Error(), "max_tokens") {
			t.Errorf("ask, stream=%v: %v", stream, err)
		}
	}
}

func TestHalfACommandIsNotUsed(t *testing.T) {
	cutServer(t, "rm -rf ./build/")
	if err := runCmd(cmdCmd, []string{"delete the build cache"}); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Errorf("cmd: %v", err)
	}
}

func TestAnswerTokensIgnoresTheDefaultLimit(t *testing.T) {
	old := cfg
	t.Cleanup(func() { cfg = old })
	cfg = config.DefaultConfig()
	if got := answerTokens(8192); got != 2048 {
		t.Errorf("a small window gets %d", got)
	}
	cfg.MaxTokens = 3000
	if got := answerTokens(8192); got != 3000 {
		t.Errorf("a limit the user set gives %d", got)
	}
}

func TestChatGivesAFailedQuestionBack(t *testing.T) {
	m := newTestChatModel(t)
	long := strings.Repeat("0123456789", 900)
	m.textarea.SetValue(long)
	if m.textarea.Value() != long {
		t.Fatalf("the input keeps %d of %d characters", len(m.textarea.Value()), len(long))
	}
	m.submit(long)
	next, _ := m.Update(responseMsg{err: io.ErrUnexpectedEOF})
	m = next.(chatModel)
	if m.textarea.Value() != long || m.err == nil || len(m.apiMessages) != 1 {
		t.Errorf("input %d, err %v, history %d", len(m.textarea.Value()), m.err, len(m.apiMessages))
	}
	// Half an answer is kept, with the error.
	useConversationsDir(t)
	m.submit("again")
	next, _ = m.Update(responseMsg{content: "half", err: &client.CutOffError{Limit: 5}})
	m = next.(chatModel)
	if s := screenText(m); m.err == nil || !strings.Contains(s, "half") || len(m.apiMessages) != 3 {
		t.Errorf("history %+v\n%s", m.apiMessages, s)
	}
}

func TestChatEscStopsTheAnswer(t *testing.T) {
	m := newTestChatModel(t)
	m.submit("hello")
	stopped := false
	m.stop = func() { stopped = true }
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m = next.(chatModel); !stopped || cmd != nil {
		t.Errorf("stopped = %v, cmd = %v", stopped, cmd != nil)
	}
	next, _ = m.Update(responseMsg{err: context.Canceled})
	if m = next.(chatModel); m.err != nil || m.textarea.Value() != "hello" {
		t.Errorf("err %v, input %q", m.err, m.textarea.Value())
	}
}

func TestTheModelListOpensWithoutTheLastFilter(t *testing.T) {
	m := newTestChatModel(t)
	open := modelsMsg{models: []client.Model{{ID: "gemma"}, {ID: "qwen"}}}
	next, _ := m.Update(open)
	m = next.(chatModel)
	m.modelList.SetFilterText("nothing like it")
	next, _ = m.Update(open)
	if m = next.(chatModel); len(m.modelList.VisibleItems()) != 2 {
		t.Errorf("%d models to choose from", len(m.modelList.VisibleItems()))
	}
}
