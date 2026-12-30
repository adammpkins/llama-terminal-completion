package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// Agent chats are saved by themselves, among the conversations of lt chat. A
// chat with --session is kept in that session instead.

// newAgentConversation starts a conversation in the current folder.
func newAgentConversation() *Conversation {
	dir, _ := os.Getwd()
	return &Conversation{Agent: true, Dir: dir}
}

// saveAgentConversation writes a conversation once the user has said something.
func saveAgentConversation(conv *Conversation, model string, messages []client.ChatMessage) error {
	first := slices.IndexFunc(messages, func(m client.ChatMessage) bool { return m.Role == "user" })
	if first < 0 {
		return nil
	}
	conv.Model, conv.Messages = model, slices.Clone(messages)
	if conv.Title == "" {
		// The message may carry a map of the project and attached files.
		typed, _, _ := strings.Cut(visibleText(messages[first].Content), referencedContentMark)
		conv.Title = generateTitle([]client.ChatMessage{{Role: "user", Content: typed}})
	}
	return saveConversation(conv)
}

// saveAgentChat keeps a chat after a turn: in its named session, or in conv,
// which may be nil.
func saveAgentChat(conv *Conversation, messages []client.ChatMessage) error {
	switch {
	case sessionName != "":
		return saveSession(sessionName, cfg.Model, messages)
	case conv != nil:
		return saveAgentConversation(conv, cfg.Model, messages)
	}
	return nil
}

// agentConversations returns the saved agent chats, newest first, with those
// held in dir before the others.
func agentConversations(dir string) ([]Conversation, error) {
	all, err := listConversations()
	if err != nil {
		return nil, err
	}
	var here, elsewhere []Conversation
	for _, c := range all {
		switch {
		case !c.Agent:
		case c.Dir == dir:
			here = append(here, c)
		default:
			elsewhere = append(elsewhere, c)
		}
	}
	return append(here, elsewhere...), nil
}

// resumeHint says when a chat was held, and where if that is not dir.
func resumeHint(c Conversation, dir string) string {
	hint := c.UpdatedAt.Local().Format("Jan 2 15:04")
	if c.Dir != "" && c.Dir != dir {
		hint += " · " + cleanLine(filepath.Base(c.Dir))
	}
	return hint
}

// resumeItems lists the saved agent chats for the palette.
func resumeItems(dir string) ([]paletteItem, error) {
	chats, err := agentConversations(dir)
	if err != nil {
		return nil, err
	}
	items := make([]paletteItem, len(chats))
	for i, c := range chats {
		items[i] = paletteItem{title: cleanLine(c.Title), hint: resumeHint(c, dir), run: "/resume " + c.ID}
	}
	return items, nil
}

// loadAgentConversation loads a saved agent chat to go on with. The notices
// say what is different now.
func loadAgentConversation(id, system string) (conv *Conversation, notices []string, err error) {
	if sessionName != "" {
		return nil, nil, fmt.Errorf("this chat is the session %q: start without --session to resume another", sessionName)
	}
	if conv, err = loadConversation(id); err != nil {
		return nil, nil, err
	}
	if !conv.Agent {
		return nil, nil, fmt.Errorf("that is not an agent chat: open it with lt chat --resume")
	}
	conv.Messages = ensureSystemMessage(system, conv.Messages)
	if n := sessionMismatchNotice(conv.Model, cfg.Model); n != "" {
		notices = append(notices, n)
	}
	if dir, _ := os.Getwd(); conv.Dir != "" && conv.Dir != dir {
		notices = append(notices, "This chat was held in "+conv.Dir+". The tools now work in the current folder.")
		conv.Dir = dir
	}
	return conv, notices, nil
}

// savedHint tells how to go on with a chat that was saved.
const savedHint = "Saved. Pick it up again with: lt chat --agent --resume"

// historyEntries shows a loaded conversation in the transcript.
func historyEntries(messages []client.ChatMessage) []*entry {
	var out []*entry
	for _, msg := range messages {
		switch msg.Role {
		case "user":
			typed, _, _ := strings.Cut(visibleText(msg.Content), referencedContentMark)
			out = append(out, &entry{kind: entryUser, text: typed})
		case "assistant":
			if strings.TrimSpace(msg.Content) == "" {
				continue // tool-call-only replies have no text to show
			}
			out = append(out, &entry{kind: entryAnswer, text: msg.Content})
		}
	}
	return out
}

// persist saves the chat after a turn. A failure is said once.
func (m *agentChatModel) persist() {
	err := saveAgentChat(m.saved, m.messages)
	if err != nil && !m.saveFailed {
		m.saveFailed = true
		m.fail(fmt.Sprintf("Could not save this chat: %v", err))
	}
}

// resume handles /resume: without an id it opens the list of saved chats.
func (m *agentChatModel) resume(id string) {
	if id == "" {
		dir, _ := os.Getwd()
		items, err := resumeItems(dir)
		switch {
		case err != nil:
			m.fail(err.Error())
		case len(items) == 0:
			m.note("No saved agent chats yet.")
		default:
			m.ui.palette = &palette{title: "Saved chats", items: items}
		}
		return
	}
	system := ""
	if len(m.messages) > 0 {
		system = m.messages[0].Content
	}
	conv, notices, err := loadAgentConversation(id, system)
	if err != nil {
		m.fail(err.Error())
		return
	}
	m.saved, m.messages = conv, slices.Clone(conv.Messages)
	m.havePlan, m.mapReady = false, false
	m.todos, m.err = nil, nil
	m.ctxTokens = 0
	m.entries = historyEntries(m.messages)
	for _, n := range notices {
		m.note(n)
	}
}
