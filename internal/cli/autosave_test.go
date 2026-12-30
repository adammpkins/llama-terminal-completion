package cli

import (
	"bufio"
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// freshChats gives a test an empty folder for conversations.
func freshChats(t *testing.T) {
	t.Helper()
	setupTestConfig("http://127.0.0.1:1")
	dir := t.TempDir()
	old, oldName := conversationsConfigDirFunc, sessionName
	conversationsConfigDirFunc = func() (string, error) { return dir, nil }
	sessionName = ""
	t.Cleanup(func() { conversationsConfigDirFunc, sessionName = old, oldName })
}

func talk(system, question, answer string) []client.ChatMessage {
	return []client.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: question},
		{Role: "assistant", Content: answer},
	}
}

func savedChats(t *testing.T) []Conversation {
	t.Helper()
	all, err := listConversations()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// Every agent chat is kept without being asked, after each turn, as one
// conversation.
func TestAgentChatSavesItself(t *testing.T) {
	freshChats(t)
	m := newTestTUIModel()
	m.saved = newAgentConversation()

	turn := func(msgs []client.ChatMessage, err error) {
		m.messages = append(m.messages, client.ChatMessage{Role: "user", Content: "q"})
		m.running = true
		next, _ := m.Update(agentTurnDoneMsg{messages: msgs, final: "a", err: err})
		m = next.(agentChatModel)
	}

	msgs := talk("s", "make a page", "done")
	turn(msgs, nil)
	all := savedChats(t)
	if len(all) != 1 {
		t.Fatalf("%d conversations saved, want 1", len(all))
	}
	wd, _ := os.Getwd()
	if c := all[0]; !c.Agent || c.Dir != wd || c.Title != "make a page" || len(c.Messages) != 3 {
		t.Errorf("saved %+v", c)
	}

	msgs = append(msgs, client.ChatMessage{Role: "user", Content: "more"}, client.ChatMessage{Role: "assistant", Content: "ok"})
	turn(msgs, nil)
	if all = savedChats(t); len(all) != 1 || len(all[0].Messages) != 5 {
		t.Fatalf("the second turn should extend the same conversation: %+v", all)
	}

	// A failed turn is not part of the conversation.
	turn(nil, errors.New("server gone"))
	if all = savedChats(t); len(all) != 1 || len(all[0].Messages) != 5 {
		t.Errorf("a failed turn changed the saved conversation: %+v", all)
	}

	// /clear starts another one and keeps the first.
	m.submit("/clear")
	turn(talk("s", "something else", "sure"), nil)
	if all = savedChats(t); len(all) != 2 {
		t.Errorf("%d conversations after /clear, want 2", len(all))
	}
}

// With --session the named session is the only copy.
func TestNamedSessionIsNotSavedTwice(t *testing.T) {
	freshChats(t)
	sessionName = "work"
	m := newTestTUIModel()
	m.saved = newAgentConversation()
	m.running = true
	m.messages = append(m.messages, client.ChatMessage{Role: "user", Content: "q"})
	m.Update(agentTurnDoneMsg{messages: talk("s", "q", "a"), final: "a"})
	if all := savedChats(t); len(all) != 0 {
		t.Errorf("saved %+v", all)
	}
	// It is written after every turn, so a crash loses nothing.
	if msgs, err := loadSession("work"); err != nil || len(msgs) != 3 {
		t.Errorf("session = %v, %v", msgs, err)
	}
}

func TestTitleSkipsAttachedContext(t *testing.T) {
	c := newAgentConversation()
	c.Messages = []client.ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "look at @a.go" + referencedContentMark + "package a"}}
	if err := saveAgentConversation(c, "m", c.Messages); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = deleteConversation(c.ID) })
	if c.Title != "look at @a.go" || c.Model != "m" {
		t.Errorf("title %q, model %q", c.Title, c.Model)
	}
}

// Two chats started in the same second are two conversations.
func TestConversationIDsDiffer(t *testing.T) {
	freshChats(t)
	a, b := newAgentConversation(), newAgentConversation()
	for i, c := range []*Conversation{a, b} {
		if err := saveAgentConversation(c, "m", talk("s", strings.Repeat("x", i+1), "a")); err != nil {
			t.Fatal(err)
		}
	}
	if a.ID == b.ID || len(savedChats(t)) != 2 {
		t.Errorf("ids %q and %q, %d saved", a.ID, b.ID, len(savedChats(t)))
	}
}

func TestResumeInAgentChat(t *testing.T) {
	freshChats(t)
	here, elsewhere, plain := newAgentConversation(), newAgentConversation(), newConversation("m")
	here.Dir, elsewhere.Dir = "/here", "/elsewhere"
	if err := saveAgentConversation(here, "m", talk("old system", "first question", "first answer")); err != nil {
		t.Fatal(err)
	}
	if err := saveAgentConversation(elsewhere, "m", talk("s", "other question", "a")); err != nil {
		t.Fatal(err)
	}
	plain.Messages = talk("s", "plain question", "a")
	if err := saveConversation(plain); err != nil {
		t.Fatal(err)
	}

	// Agent chats only, those of this folder first although others are newer.
	items, err := resumeItems("/here")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].title != "first question" || items[0].run != "/resume "+here.ID || items[1].title != "other question" {
		t.Fatalf("items = %+v", items)
	}

	// /resume opens the list; choosing an entry continues it.
	m := newTestTUIModel()
	m.saved = newAgentConversation()
	m.submit("/resume")
	if m.ui.palette == nil || len(m.ui.palette.items) != 2 {
		t.Fatal("/resume should open the list of saved chats")
	}
	m.ui.palette = nil
	m.submit("/resume " + here.ID)
	if m.saved.ID != here.ID || len(m.messages) != 3 || m.messages[1].Content != "first question" {
		t.Fatalf("resumed %q with %d messages", m.saved.ID, len(m.messages))
	}
	shown := ""
	for _, e := range m.entries {
		shown += e.text + "\n"
	}
	if !strings.Contains(shown, "first question") || !strings.Contains(shown, "first answer") {
		t.Errorf("the conversation is not on the screen: %q", shown)
	}

	// One that does not exist leaves everything as it is.
	m.submit("/resume 1999-01-01")
	if m.saved.ID != here.ID || len(m.messages) != 3 {
		t.Error("an unknown id replaced the conversation")
	}
}

func TestResumeWithNothingSaved(t *testing.T) {
	freshChats(t)
	m := newTestTUIModel()
	m.submit("/resume")
	if m.ui.palette != nil {
		t.Error("an empty list opened")
	}
	if len(m.entries) == 0 {
		t.Error("nothing says that there are no saved chats")
	}
}

// The plain chat has no tools, so it does not offer the agent's chats.
func TestPlainChatListsOnlyPlainChats(t *testing.T) {
	freshChats(t)
	if err := saveAgentConversation(newAgentConversation(), "m", talk("s", "agent question", "a")); err != nil {
		t.Fatal(err)
	}
	plain := newConversation("m")
	plain.Messages = talk("s", "plain question", "a")
	if err := saveConversation(plain); err != nil {
		t.Fatal(err)
	}
	m := &chatModel{}
	msg := m.fetchConversations()().(conversationsMsg)
	if len(msg.conversations) != 1 || msg.conversations[0].Title != "plain question" {
		t.Errorf("listed %+v", msg.conversations)
	}
}

// The line chat saves too, and /clear starts a new conversation.
func TestAgentREPLSavesItself(t *testing.T) {
	freshChats(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Hello there."}}]}`))
	}))
	defer server.Close()
	setupTestConfig(server.URL)
	cfg.Stream = false
	var out bytes.Buffer
	in := bufio.NewReader(strings.NewReader("hello one\n/clear\nhello two\nexit\n"))
	if err := runAgenticChat(in, &out); err != nil {
		t.Fatal(err)
	}
	all := savedChats(t)
	if len(all) != 2 || !all[0].Agent {
		t.Fatalf("saved %+v\n%s", all, out.String())
	}
}
