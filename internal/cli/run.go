package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/spf13/cobra"
)

var (
	copyOutput bool
)

var quickCmd = &cobra.Command{
	Use:   "quick [prompt]",
	Short: "Generate and run a command without confirmation",
	Long: `Generate a command from your description and run it immediately.

Unlike 'cmd', this skips confirmation (use with caution).
Outputs the command before running for transparency.

Examples:
  lt quick "show disk usage"
  lt quick "list running docker containers"`,
	Args: cobra.MinimumNArgs(1),
	RunE: executeQuickCmd,
}

var copyCmd = &cobra.Command{
	Use:   "copy [question]",
	Short: "Ask a question and copy the response to clipboard",
	Long: `Like 'ask', but copies the response to your clipboard.

Examples:
  lt copy "Write a bash function to check if a port is open"
  lt copy "Generate a .gitignore for a Go project"`,
	Args: cobra.MinimumNArgs(1),
	RunE: runCopy,
}

func init() {
	rootCmd.AddCommand(quickCmd)
	rootCmd.AddCommand(copyCmd)

	// Add --copy flag to ask command
	askCmd.Flags().BoolVarP(&copyOutput, "copy", "c", false, "Copy response to clipboard")
	askCmd.Flags().StringVar(&schemaPath, "schema", "", "Path to a JSON Schema; returns structured JSON output")
	askCmd.Flags().StringSliceVar(&imagePaths, "image", nil, "Attach image file(s) or URL(s) for vision models")
	askCmd.Flags().StringVar(&sessionName, "session", "", "Reuse and extend a named session for context")
}

// sessionName is the value of the --session flag (shared by ask and agent).
var sessionName string

func executeQuickCmd(cmd *cobra.Command, args []string) error {
	description := strings.Join(args, " ")

	apiClient := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)

	systemPrompt := `You are a command-line expert. Generate a single shell command that accomplishes the user's task.
Output ONLY the command, nothing else. No explanations, no markdown, no code blocks.
The command runs in ` + shellrun.Describe(cfg.Shell) + `: use its syntax and common commands.`

	messages := []client.ChatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: description},
	}

	resp, err := apiClient.ChatCompletion(messages, commandTokens, 0.3)
	if err != nil {
		return fmt.Errorf("failed to generate command: %w", err)
	}

	command, err := commandFrom(resp)
	if err != nil {
		return err
	}

	// Show the command
	fmt.Println()
	printInfo("$ ")
	fmt.Println(command)
	fmt.Println()

	// Check for dangerous patterns
	if isDangerous(command) {
		printWarning("⚠️  Dangerous command detected - aborting")
		return fmt.Errorf("command blocked for safety")
	}

	// Execute
	return executeCommand(command)
}

func runCopy(cmd *cobra.Command, args []string) error {
	question := strings.Join(args, " ")

	apiClient := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)

	messages := []client.ChatMessage{
		{
			Role:    "system",
			Content: "You are a helpful AI assistant. Provide clear, concise, and accurate answers. IMPORTANT: Do NOT use any markdown formatting. No **bold**, no ### headers, no ``` code blocks. Write everything as plain text.",
		},
		{
			Role:    "user",
			Content: question,
		},
	}

	fmt.Println()

	response, err := getAnswer(context.Background(), apiClient, messages, func(s string) { fmt.Print(answerText(s)) })
	fmt.Println()
	fmt.Println()
	if err != nil {
		return err
	}

	// Copy to clipboard
	if err := copyToClipboard(response); err != nil {
		printWarning("Could not copy to clipboard: %v", err)
	} else {
		printSuccess("✓ Copied to clipboard")
	}

	return nil
}

// handleCopyFlag is called after ask command to optionally copy output
func handleCopyFlag(response string) {
	if copyOutput && response != "" {
		if err := copyToClipboard(response); err != nil {
			printWarning("Could not copy to clipboard: %v", err)
		} else {
			printSuccess("✓ Copied to clipboard")
		}
	}
}
