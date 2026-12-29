package cli

import (
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

func TestApiMessagesToDisplayOmitsSystem(t *testing.T) {
	msgs := []client.ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "system", Content: "another system"}, // system in the middle is also dropped
		{Role: "user", Content: "bye"},
	}

	got := apiMessagesToDisplay(msgs)
	if len(got) != 3 {
		t.Fatalf("expected 3 display messages, got %d", len(got))
	}
	if got[0].Role != "user" || got[0].Content != "hi" {
		t.Errorf("first display msg = %+v, want user/hi", got[0])
	}
	if got[1].Role != "assistant" || got[1].Content != "hello" {
		t.Errorf("second display msg = %+v, want assistant/hello", got[1])
	}
	if got[2].Role != "user" || got[2].Content != "bye" {
		t.Errorf("third display msg = %+v, want user/bye", got[2])
	}
}

func TestApiMessagesToDisplayAllSystem(t *testing.T) {
	msgs := []client.ChatMessage{
		{Role: "system", Content: "sys1"},
		{Role: "system", Content: "sys2"},
	}
	got := apiMessagesToDisplay(msgs)
	if len(got) != 0 {
		t.Errorf("expected 0 display messages for all-system, got %d", len(got))
	}
}

func TestApiMessagesToDisplayEmpty(t *testing.T) {
	got := apiMessagesToDisplay(nil)
	if len(got) != 0 {
		t.Errorf("expected 0 messages, got %d", len(got))
	}
}

func TestEnsureSystemMessagePrependsWhenMissing(t *testing.T) {
	msgs := []client.ChatMessage{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi"},
	}
	got := ensureSystemMessage("system prompt", msgs)
	if len(got) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(got))
	}
	if got[0].Role != "system" || got[0].Content != "system prompt" {
		t.Errorf("first msg = %+v, want system/system prompt", got[0])
	}
	if got[1].Role != "user" || got[1].Content != "hello" {
		t.Errorf("second msg = %+v, want user/hello", got[1])
	}
}

func TestEnsureSystemMessageKeepsExisting(t *testing.T) {
	msgs := []client.ChatMessage{
		{Role: "system", Content: "existing system"},
		{Role: "user", Content: "hello"},
	}
	got := ensureSystemMessage("fallback", msgs)
	if len(got) != 2 {
		t.Fatalf("expected 2 messages (unchanged), got %d", len(got))
	}
	if got[0].Content != "existing system" {
		t.Errorf("first msg = %+v, want existing system preserved", got[0])
	}
}

func TestEnsureSystemMessageEmpty(t *testing.T) {
	got := ensureSystemMessage("system prompt", nil)
	if len(got) != 1 {
		t.Fatalf("expected 1 message, got %d", len(got))
	}
	if got[0].Role != "system" || got[0].Content != "system prompt" {
		t.Errorf("got %+v, want system/system prompt", got[0])
	}
}

func TestSessionMismatchNoticeNoMismatch(t *testing.T) {
	if s := sessionMismatchNotice("gpt-4", "gpt-4"); s != "" {
		t.Errorf("expected empty notice for matching models, got %q", s)
	}
	if s := sessionMismatchNotice("", "gpt-4"); s != "" {
		t.Errorf("expected empty notice for empty session model, got %q", s)
	}
}

func TestSessionMismatchNoticeWithMismatch(t *testing.T) {
	s := sessionMismatchNotice("gpt-4", "gpt-3.5-turbo")
	if s == "" {
		t.Fatal("expected non-empty notice for mismatched models")
	}
	if !strings.Contains(s, "gpt-4") || !strings.Contains(s, "gpt-3.5-turbo") {
		t.Errorf("notice should mention both models: %q", s)
	}
}

func TestNewChatModelSeedsSessionWithoutSystem(t *testing.T) {
	cfg = &config.Config{BaseURL: "http://localhost", APIKey: "k", Model: "test-model"}
	history := []client.ChatMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	}
	m := newChatModel(history)
	if m.apiMessages[0].Role != "system" {
		t.Fatalf("expected seeded history to start with a system message, got %q", m.apiMessages[0].Role)
	}
	if m.apiMessages[0].Content == cfg.Model {
		t.Fatalf("system message contains the model name instead of a prompt: %q", m.apiMessages[0].Content)
	}
	wantSys := newConversation(cfg.Model).Messages[0].Content
	if m.apiMessages[0].Content != wantSys {
		t.Fatalf("unexpected system prompt:\n got %q\nwant %q", m.apiMessages[0].Content, wantSys)
	}
	if len(m.messages) != 2 || m.messages[0].Role != "user" || m.messages[1].Role != "assistant" {
		t.Fatalf("display messages not seeded correctly: %+v", m.messages)
	}
}
