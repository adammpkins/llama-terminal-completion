package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/spf13/cobra"
)

// HistoryEntry represents a single conversation in history
type HistoryEntry struct {
	Timestamp time.Time            `json:"timestamp"`
	Model     string               `json:"model"`
	Messages  []client.ChatMessage `json:"messages"`
}

var historyCmd = &cobra.Command{
	Use:   "history",
	Short: "View and manage chat history",
	Long: `View and manage your chat conversation history.

Examples:
  lt history list        List recent conversations
  lt history show <id>   Show a saved conversation
  lt history delete <id> Delete a saved conversation
  lt history clear       Clear all history`,
}

var historyListCmd = &cobra.Command{
	Use:   "list",
	Short: "List saved conversations",
	RunE: func(cmd *cobra.Command, args []string) error {
		conversations, err := listConversations()
		if err != nil {
			return err
		}

		if len(conversations) == 0 {
			fmt.Println("No saved conversations found.")
			fmt.Println("Start a chat with: lt chat")
			return nil
		}

		fmt.Println()
		printInfo("Saved Conversations\n")
		fmt.Println("────────────────────────────────────────────────────────────────")

		for i, conv := range conversations {
			// Show up to 20 conversations
			if i >= 20 {
				fmt.Printf("  ... and %d more\n", len(conversations)-20)
				break
			}

			// Truncate title if too long
			title := cleanLine(conv.Title)
			if r := []rune(title); len(r) > 40 {
				title = string(r[:37]) + "..."
			}
			if conv.Agent {
				title += " (agent)"
			}

			fmt.Printf("  %-18s │ %-10s │ %s\n",
				conv.ID,
				cleanLine(conv.Model),
				title)
		}
		fmt.Println()
		fmt.Println("Resume with: lt chat --resume (agent chats: lt chat --agent --resume)")
		fmt.Println("Show with:   lt history show <id>")
		fmt.Println("Delete with: lt history delete <id>")
		return nil
	},
}

var historyClearCmd = &cobra.Command{
	Use:   "clear",
	Short: "Clear all saved conversations",
	RunE: func(cmd *cobra.Command, args []string) error {
		// Delete all conversation files
		conversations, err := listConversations()
		if err != nil {
			return err
		}

		for _, conv := range conversations {
			_ = deleteConversation(conv.ID)
		}

		// Also clear legacy history file
		path := getHistoryPath()
		_ = os.Remove(path)

		printSuccess(fmt.Sprintf("✓ Cleared %d conversation(s)", len(conversations)))
		return nil
	},
}

var historyShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "Show a saved conversation",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := strings.TrimSpace(args[0])
		if id == "" {
			return fmt.Errorf("conversation ID cannot be empty")
		}
		conv, err := loadConversation(id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("conversation not found: %s", cleanLine(id))
			}
			return err
		}

		out := cmd.OutOrStdout()
		if conv.Title != "" {
			_, _ = fmt.Fprintf(out, "Title: %s\n", cleanLine(conv.Title))
		}
		date := conv.UpdatedAt
		if date.IsZero() {
			date = conv.CreatedAt
		}
		if !date.IsZero() {
			_, _ = fmt.Fprintf(out, "Date:  %s\n", date.Local().Format("2006-01-02 15:04"))
		}
		if conv.Model != "" {
			_, _ = fmt.Fprintf(out, "Model: %s\n", cleanLine(conv.Model))
		}
		for _, m := range conv.Messages {
			if m.Role == "system" {
				continue
			}
			_, _ = fmt.Fprintf(out, "\n[%s]\n%s\n", cleanLine(m.Role), formatMessageBody(m))
		}
		return nil
	},
}

func formatMessageBody(m client.ChatMessage) string {
	var parts []string
	if text := shellrun.Display(visibleText(m.Content)); text != "" {
		parts = append(parts, text)
	}
	for _, p := range m.Parts {
		if p.Type == "image_url" {
			parts = append(parts, "[image]")
		}
	}
	if len(m.ToolCalls) > 0 {
		names := make([]string, 0, len(m.ToolCalls))
		for _, tc := range m.ToolCalls {
			if name := cleanLine(tc.Function.Name); name != "" {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			label := "tool call"
			if len(names) > 1 {
				label = "tool calls"
			}
			parts = append(parts, fmt.Sprintf("[%s: %s]", label, strings.Join(names, ", ")))
		}
	}
	return strings.Join(parts, "\n")
}

var historyDeleteCmd = &cobra.Command{
	Use:   "delete <id>",
	Short: "Delete a saved conversation",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if err := deleteConversation(id); err != nil {
			return err
		}
		printSuccess("✓ Conversation deleted: " + id)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(historyCmd)
	historyCmd.AddCommand(historyListCmd)
	historyCmd.AddCommand(historyShowCmd)
	historyCmd.AddCommand(historyClearCmd)
	historyCmd.AddCommand(historyDeleteCmd)
}

// Injectable functions for testing
var (
	userConfigDirFunc = os.UserConfigDir
	userHomeDirFunc   = os.UserHomeDir
	mkdirAllFunc      = os.MkdirAll
	writeFileFunc     = os.WriteFile
)

// getHistoryPath returns the path to the history file
func getHistoryPath() string {
	if configDir, err := userConfigDirFunc(); err == nil {
		return filepath.Join(configDir, "lt", "history.json")
	}
	if home, err := userHomeDirFunc(); err == nil {
		return filepath.Join(home, ".lt_history.json")
	}
	return ".lt_history.json"
}

// loadHistory loads chat history from file
func loadHistory() ([]HistoryEntry, error) {
	path := getHistoryPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}

	var history []HistoryEntry
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, err
	}

	return history, nil
}

// saveHistory saves a conversation to history
func saveHistory(messages []client.ChatMessage, model string) error {
	history, err := loadHistory()
	if err != nil {
		history = []HistoryEntry{}
	}

	// Add new entry
	entry := HistoryEntry{
		Timestamp: time.Now(),
		Model:     model,
		Messages:  messages,
	}
	history = append([]HistoryEntry{entry}, history...)

	// Keep only last 100 conversations
	if len(history) > 100 {
		history = history[:100]
	}

	// Ensure directory exists
	path := getHistoryPath()
	if err := mkdirAllFunc(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		return err
	}

	return writeFileFunc(path, data, 0644)
}
