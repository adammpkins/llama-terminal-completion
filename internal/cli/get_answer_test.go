package cli

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	if got := answerTokens(262144); got != 65536 {
		t.Errorf("a large window gets %d", got)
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

func TestClearKeepsTheSavedChat(t *testing.T) {
	freshChats(t)
	m := newTestChatModel(t)
	say := func(q, a string) {
		m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "user", Content: q}, client.ChatMessage{Role: "assistant", Content: a})
		m.save()
	}
	say("the long talk", "yes")
	m.submit("/clear")
	if len(m.apiMessages) != 1 {
		t.Errorf("%d messages left after /clear", len(m.apiMessages))
	}
	say("something else", "sure")
	if all := savedChats(t); len(all) != 2 {
		t.Errorf("%d chats saved, want 2", len(all))
	}
}

func TestAChatThatCannotBeSavedSaysSo(t *testing.T) {
	freshChats(t)
	m := newTestChatModel(t)
	dir := t.TempDir()
	put(t, filepath.Join(dir, "lt"), "a file where the folder should be")
	conversationsConfigDirFunc = func() (string, error) { return dir, nil }
	m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "user", Content: "hi"})
	m.save()
	if m.err == nil || !strings.Contains(m.err.Error(), "not saved") {
		t.Errorf("err = %v", m.err)
	}
}

func TestChatAttachesFiles(t *testing.T) {
	m := newTestChatModel(t)
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("THE-CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	typed := `what is in @"` + path + `" and @./missing.txt`
	m.submit(typed)
	if got := m.apiMessages[len(m.apiMessages)-1].Content; !strings.Contains(got, "THE-CONTENT") {
		t.Errorf("the model gets %q", got)
	}
	if s := screenText(m); strings.Contains(s, "THE-CONTENT") || !strings.Contains(s, "characters of referenced content") || !strings.Contains(s, "was not attached") {
		t.Errorf("screen:\n%s", s)
	}
	next, _ := m.Update(responseMsg{err: io.ErrUnexpectedEOF})
	if m = next.(chatModel); m.textarea.Value() != typed || len(m.messages) != 0 || len(m.apiMessages) != 1 {
		t.Errorf("after a failure: input %q, %+v", m.textarea.Value(), m.messages)
	}
}

func TestPlainChatAttachesFiles(t *testing.T) {
	agentSandbox(t)
	if err := os.WriteFile("note.txt", []byte("THE-CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	cfg.BaseURL = srv.URL
	_ = runChatWithReader(bufio.NewReader(strings.NewReader("see @note.txt\nexit\n")), io.Discard)
	if !strings.Contains(got, "THE-CONTENT") {
		t.Errorf("the model gets %q", got)
	}
}
