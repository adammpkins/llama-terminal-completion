package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/spf13/cobra"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage LlamaTerm configuration",
	Long: `View and manage LlamaTerm configuration.

Examples:
  lt config show      Show current configuration
  lt config path      Show config file location
  lt config init      Create a config file with defaults`,
}

var configShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show current configuration",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println()
		printInfo("LlamaTerm Configuration\n")
		fmt.Println("─────────────────────────")
		fmt.Printf("  Base URL:     %s\n", cfg.BaseURL)
		fmt.Printf("  Model:        %s\n", cfg.Model)
		if n := len(cfg.APIKey); n > 0 && n < 12 {
			fmt.Printf("  API Key:      (set)\n") // too short to show a part of
		} else if n > 0 {
			fmt.Printf("  API Key:      %s...%s\n", cfg.APIKey[:4], cfg.APIKey[len(cfg.APIKey)-4:])
		} else {
			fmt.Printf("  API Key:      (not set)\n")
		}
		fmt.Printf("  Max Tokens:   %d\n", cfg.MaxTokens)
		fmt.Printf("  Temperature:  %.1f\n", cfg.Temperature)
		fmt.Printf("  Streaming:    %t\n", cfg.Stream)
		fmt.Printf("  Confirm Cmds: %t\n", cfg.ConfirmCommands)
		fmt.Printf("  Shell:        %s\n", shellrun.ResolveShell(cfg.Shell))
		fmt.Println()
		return nil
	},
}

var configPathCmd = &cobra.Command{
	Use:         "path",
	Annotations: createsConfig,
	Short:       "Show config file location",
	Run: func(cmd *cobra.Command, args []string) {
		path := config.GetConfigPath()
		fmt.Println(path)

		// Check if it exists
		if _, err := os.Stat(path); os.IsNotExist(err) {
			printWarning("(file does not exist - run 'lt config init' to create)")
		}
	},
}

var configInitCmd = &cobra.Command{
	Use:         "init",
	Annotations: createsConfig,
	Short:       "Create a config file with defaults",
	RunE: func(cmd *cobra.Command, args []string) error {
		path := config.GetConfigPath()

		// Check if already exists
		if _, err := os.Stat(path); err == nil {
			printWarning("Config file already exists at: %s", path)
			fmt.Print("Overwrite? [y/N]: ")
			var response string
			_, _ = fmt.Scanln(&response)
			if response != "y" && response != "Y" {
				return nil
			}
		}

		// Create directory if needed
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create config directory: %w", err)
		}

		// Write default config
		configContent := `# LlamaTerm Configuration
# https://github.com/adammpkins/llama-terminal-completion

# API endpoint (works with any OpenAI-compatible API)
base_url: http://localhost:11434/v1

# Model to use
model: llama3.2

# API key (optional for local endpoints like Ollama)
api_key: ""

# Generation settings
max_tokens: 8192      # limit for one answer, what the model thinks first included
temperature: 0.7

# Behavior
stream: true
confirm_commands: true
# shell: /bin/bash  # default: $SHELL, else sh; on Windows Git Bash, else PowerShell
default_role: ""

# Structured output: auto | native | prompt
structured_output_mode: auto

# Embedding model used by lt rag
embedding_model: nomic-embed-text

# Agent (lt agent, lt chat --agent)
context_window: 0     # tokens the server accepts; 0 = ask the server
agent_max_tokens: 0   # limit for one agent answer; 0 = pick one that fits the window
repo_map: true        # show the model a map of the git repository
subagents: true       # let the model hand side tasks to a subagent

# Look of the full-screen chats (lt chat, lt chat --agent)
ui:
  theme: auto         # auto (ask the terminal) | dark | light
  motion: auto        # auto (follow the system's "reduce motion") | on | off
  images: auto        # auto (pictures where the terminal shows them) | off
  notify: true        # tell the terminal when an answer is ready or an approval
                      # waits while you look at another window

# ─────────────────────────────────────────────────────
# Provider Examples:
# ─────────────────────────────────────────────────────
#
# Ollama (default, no API key needed):
#   base_url: http://localhost:11434/v1
#   model: llama3.2
#
# LM Studio:
#   base_url: http://localhost:1234/v1
#   model: local-model
#
# OpenAI:
#   base_url: https://api.openai.com/v1
#   model: gpt-4o-mini
#   api_key: sk-...
#
# Anthropic (via OpenAI-compatible proxy):
#   base_url: https://your-proxy.com/v1
#   model: claude-3-sonnet
#   api_key: ...
`

		if err := os.WriteFile(path, []byte(configContent), 0644); err != nil {
			return fmt.Errorf("failed to write config: %w", err)
		}

		printSuccess("✓ Created config file: %s", path)
		fmt.Println()
		fmt.Println("Edit this file to configure LlamaTerm for your API provider.")
		return nil
	},
}

func init() {
	rootCmd.AddCommand(configCmd)
	configCmd.AddCommand(configShowCmd)
	configCmd.AddCommand(configPathCmd)
	configCmd.AddCommand(configInitCmd)
}
