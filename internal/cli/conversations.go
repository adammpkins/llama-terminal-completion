package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// Conversation represents a single chat conversation
type Conversation struct {
	ID        string               `json:"id"`
	Title     string               `json:"title"`
	CreatedAt time.Time            `json:"created_at"`
	UpdatedAt time.Time            `json:"updated_at"`
	Model     string               `json:"model"`
	Messages  []client.ChatMessage `json:"messages"`
	// Agent marks a chat that was held with tools, Dir the folder it was
	// held in.
	Agent bool   `json:"agent,omitempty"`
	Dir   string `json:"dir,omitempty"`
}

// Injectable functions for testing
var (
	conversationsConfigDirFunc = os.UserConfigDir
	conversationsHomeDirFunc   = os.UserHomeDir
	conversationsMkdirAllFunc  = os.MkdirAll
	conversationsWriteFileFunc = os.WriteFile
	conversationsReadDirFunc   = os.ReadDir
	conversationsReadFileFunc  = os.ReadFile
	conversationsRemoveFunc    = os.Remove
)

// getConversationsDir returns the path to the conversations directory
func getConversationsDir() string {
	if configDir, err := conversationsConfigDirFunc(); err == nil {
		return filepath.Join(configDir, "lt", "conversations")
	}
	if home, err := conversationsHomeDirFunc(); err == nil {
		return filepath.Join(home, ".lt", "conversations")
	}
	return filepath.Join(".", ".lt", "conversations")
}

// generateConversationID creates a unique ID based on timestamp
func generateConversationID() string {
	return time.Now().Format("2006-01-02_150405")
}

// generateTitle creates a title from the first user message
func generateTitle(messages []client.ChatMessage) string {
	for _, msg := range messages {
		if msg.Role == "user" {
			// One line without control characters: it is also part of the
			// file's name, where Windows does not take them.
			title := strings.Join(strings.FieldsFunc(msg.Content, func(r rune) bool {
				return unicode.IsSpace(r) || unicode.IsControl(r)
			}), " ")
			// Truncate to 50 chars max
			if r := []rune(title); len(r) > 50 {
				title = string(r[:47]) + "..."
			}
			if title != "" {
				return title
			}
		}
	}
	return "Untitled Conversation"
}

// sanitizeFilename removes characters that aren't safe for filenames
func sanitizeFilename(s string) string {
	// Replace unsafe characters with underscore
	unsafe := []string{"/", "\\", ":", "*", "?", "\"", "<", ">", "|"}
	result := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) { // Windows refuses them in a name.
			return '_'
		}
		return r
	}, s)
	for _, char := range unsafe {
		result = strings.ReplaceAll(result, char, "_")
	}
	return result
}

// listConversations returns all saved conversations, sorted by most recent first
func listConversations() ([]Conversation, error) {
	dir := getConversationsDir()
	entries, err := conversationsReadDirFunc(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Conversation{}, nil
		}
		return nil, fmt.Errorf("failed to read conversations directory: %w", err)
	}

	var conversations []Conversation
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		conv, err := loadConversationFromFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue // Skip corrupted files
		}
		conversations = append(conversations, *conv)
	}

	// Sort by UpdatedAt descending (most recent first)
	sort.Slice(conversations, func(i, j int) bool {
		return conversations[i].UpdatedAt.After(conversations[j].UpdatedAt)
	})

	return conversations, nil
}

// loadConversation loads a conversation by ID
func loadConversation(id string) (*Conversation, error) {
	dir := getConversationsDir()

	entries, err := conversationsReadDirFunc(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read conversations directory: %w", err)
	}
	name, err := conversationFile(entries, id)
	if err != nil {
		return nil, err
	}
	return loadConversationFromFile(filepath.Join(dir, name))
}

// conversationFile finds the file of an ID, or of the start of one that a user
// typed, in the entries of the folder. A start that fits several chats is an
// error that lists them: taking one of them could delete the wrong chat.
func conversationFile(entries []os.DirEntry, id string) (string, error) {
	var names, ids []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		fileID := conversationIDOf(entry.Name())
		if id == "" || !strings.HasPrefix(fileID, id) {
			continue
		}
		if fileID == id { // "X" is not "X-2"
			return entry.Name(), nil
		}
		names = append(names, entry.Name())
		ids = append(ids, "  "+strings.TrimSuffix(strings.Replace(entry.Name(), fileID+"_", fileID+"  ", 1), ".json"))
	}
	switch len(names) {
	case 0:
		return "", fmt.Errorf("conversation not found: %s", id)
	case 1:
		return names[0], nil
	}
	const shown = 10
	if n := len(ids); n > shown {
		ids = append(ids[:shown], fmt.Sprintf("  and %d more", n-shown))
	}
	return "", fmt.Errorf("%q fits %d conversations, type more of the ID:\n%s", id, len(names), strings.Join(ids, "\n"))
}

// generatedID is what generateConversationID and saveConversation make.
var generatedID = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{6}(-\d+)?`)

// conversationIDOf returns the ID in a file name of the form ID_title.json.
func conversationIDOf(name string) string {
	if id := generatedID.FindString(name); id != "" {
		return id
	}
	id, _, _ := strings.Cut(strings.TrimSuffix(name, ".json"), "_")
	return id
}

// loadConversationFromFile loads a conversation from a specific file path
func loadConversationFromFile(path string) (*Conversation, error) {
	data, err := conversationsReadFileFunc(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read conversation file: %w", err)
	}

	var conv Conversation
	if err := json.Unmarshal(data, &conv); err != nil {
		return nil, fmt.Errorf("failed to parse conversation: %w", err)
	}

	return &conv, nil
}

// saveConversation saves or updates a conversation
func saveConversation(conv *Conversation) error {
	// Ensure directory exists
	dir := getConversationsDir()
	if err := conversationsMkdirAllFunc(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create conversations directory: %w", err)
	}

	// Generate ID if new conversation
	if conv.ID == "" {
		conv.ID = generateConversationID()
		// Two chats can start in the same second.
		if entries, err := conversationsReadDirFunc(dir); err == nil {
			taken := func(id string) bool {
				return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), id+"_") })
			}
			for base, n := conv.ID, 2; taken(conv.ID); n++ {
				conv.ID = fmt.Sprintf("%s-%d", base, n)
			}
		}
		conv.CreatedAt = time.Now()
	}

	// Auto-generate title if empty
	if conv.Title == "" {
		conv.Title = generateTitle(conv.Messages)
	}

	// Update timestamp
	conv.UpdatedAt = time.Now()

	// Create filename: ID_sanitized-title.json
	safeTitle := sanitizeFilename(conv.Title)
	if r := []rune(safeTitle); len(r) > 30 {
		safeTitle = string(r[:30])
	}
	filename := fmt.Sprintf("%s_%s.json", conv.ID, safeTitle)
	path := filepath.Join(dir, filename)

	// Marshal and save
	data, err := json.MarshalIndent(conv, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal conversation: %w", err)
	}

	// It can hold what the tools read, so it is the user's alone.
	if err := replaceFile(path, data, conversationsWriteFileFunc); err != nil {
		return err
	}
	// Delete the old file if the title changed (the name would be different).
	_ = deleteConversationFiles(conv.ID, path)
	return nil
}

// replaceFile writes a private file under another name first and then moves it
// into place, so that a full disk or a closed window in the middle leaves the
// old file whole.
func replaceFile(path string, data []byte, write func(string, []byte, os.FileMode) error) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	err := write(tmp, data, 0o600)
	for try := 0; err == nil; try++ {
		// A virus scanner or another lt may have the file open for a moment.
		if err = os.Rename(tmp, path); err == nil || try == 5 {
			break
		}
		time.Sleep(50 * time.Millisecond)
		err = nil
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// deleteConversationFiles removes any existing files for this ID except the current one
func deleteConversationFiles(id string, exceptPath string) error {
	dir := getConversationsDir()
	entries, err := conversationsReadDirFunc(dir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), id+"_") && strings.HasSuffix(entry.Name(), ".json") {
			fullPath := filepath.Join(dir, entry.Name())
			if fullPath != exceptPath {
				_ = conversationsRemoveFunc(fullPath)
			}
		}
	}
	return nil
}

// deleteConversation removes a conversation by ID
func deleteConversation(id string) error {
	dir := getConversationsDir()
	entries, err := conversationsReadDirFunc(dir)
	if err != nil {
		return fmt.Errorf("failed to read conversations directory: %w", err)
	}

	name, err := conversationFile(entries, id)
	if err != nil {
		return err
	}
	if err := conversationsRemoveFunc(filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("failed to delete conversation: %w", err)
	}
	return nil
}

// newConversation creates a new conversation with initial system message
func newConversation(model string) *Conversation {
	return &Conversation{
		Model: model,
		Messages: []client.ChatMessage{
			{Role: "system", Content: "You are a helpful AI assistant. Be concise but thorough. Format code with markdown."},
		},
	}
}
