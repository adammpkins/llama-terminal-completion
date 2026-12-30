package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The agent wrote a file and then the server failed: what it did stays in the
// chat, on disk too, or the next message goes to a model that knows nothing of it.
func TestTUIKeepsTheWorkOfAFailedTurn(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("write_file", `{"path":"a.txt","content":"x"}`), "not json", answer("fine"))
	sessionName = "work"
	t.Cleanup(func() { sessionName = "" })
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m = say(t, m, "write it")
		if m.err == nil {
			t.Error("no error")
		}
		sess, err := loadSessionFull("work")
		if err != nil || sess == nil || len(sess.Messages) < 4 {
			t.Errorf("not saved: %+v, %v", sess, err)
		}
		return say(t, m, "go on")
	})
	if b := (*bodies)[2]; !strings.Contains(b, "a.txt") || !strings.Contains(b, "ended before the task") {
		t.Errorf("the model does not hear of its work: %s", b)
	}
}

func TestTUICtrlCStopsTheTurnFirst(t *testing.T) {
	agentSandbox(t)
	hang := make(chan struct{})
	asked := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(hang); srv.Close() })
	cfg.BaseURL = srv.URL
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m.submit("a long job")
		<-asked
		ctrlC := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
		next, cmd := m.Update(ctrlC)
		if m = next.(agentChatModel); cmd != nil {
			t.Error("the first Ctrl+C must not end the chat")
		}
		for limit := time.After(10 * time.Second); m.running; {
			select {
			case msg := <-m.events:
				next, _ = m.Update(msg)
				m = next.(agentChatModel)
			case <-limit:
				t.Fatal("the turn did not stop")
			}
		}
		if m.err != nil || m.textarea.Value() != "a long job" {
			t.Errorf("err %v, input %q", m.err, m.textarea.Value())
		}
		if _, cmd = m.Update(ctrlC); cmd == nil {
			t.Error("the second Ctrl+C must end the chat")
		}
		return m
	})
}

// Leaving in the middle of a turn waits for it, so what it did is saved.
func TestTUILeavingSavesTheRunningTurn(t *testing.T) {
	agentSandbox(t, toolCall("write_file", `{"path":"a.txt","content":"x"}`), answer("done"))
	sessionName = "left"
	t.Cleanup(func() { sessionName = "" })
	driveTUI(t, func(m agentChatModel) agentChatModel {
		m.submit("write it")
		for i := 0; i < 500; i++ {
			if _, err := os.Stat("a.txt"); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return m
	})
	sess, err := loadSessionFull("left")
	if err != nil || sess == nil || len(sess.Messages) < 4 {
		t.Errorf("the turn is not in the session: %+v, %v", sess, err)
	}
}
