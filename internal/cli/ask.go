package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/instructions"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// stdinForQuestion can be overridden in tests
var stdinForQuestion io.Reader = nil

var askCmd = &cobra.Command{
	Use:   "ask [question]",
	Short: "Ask a question to the AI assistant",
	Long: `Ask a question and get an AI-powered response.

Examples:
  lt ask "What is the capital of France?"
  lt ask "Explain how TCP/IP works"
  echo "What is 2+2?" | lt ask
  git diff | lt ask "What changed here?"

Text piped in is added to the question. Only the question expands @file, @glob
and @url references, piped text never does.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runAsk,
}

func runAsk(cmd *cobra.Command, args []string) error {
	typed, piped, err := readInput(args, stdinForQuestion)
	if err != nil {
		return err
	}
	if typed, err = expandReferences(typed); err != nil {
		return err
	}
	return askModel(typed, piped)
}

// askModel sends the question the user typed and the text that came from
// somewhere else, either of which may be empty.
func askModel(typed, piped string) error {
	question := joinInput(typed, piped)
	if question == "" {
		return fmt.Errorf("no question provided")
	}

	// Augment with retrieved context if --rag was given.
	var ragSources []string
	if ragFlag != "" {
		search := typed
		if search == "" {
			search = piped
		}
		ctxText, sources, err := ragContext(ragFlag, search, 5)
		if err != nil {
			return err
		}
		if ctxText != "" {
			question = question + "\n\n" + ctxText
			ragSources = sources
		}
	}

	// Create API client
	apiClient := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)

	// Structured output mode short-circuits the normal text path.
	if schemaPath != "" {
		return runAskStructured(apiClient, question)
	}

	// Build messages. A selected role overrides the default system prompt.
	systemPrompt := "You are a helpful AI assistant. Provide clear, concise, and accurate answers. IMPORTANT: Do NOT use any markdown formatting. No **bold**, no *italics*, no ### headers, no ``` code blocks, no bullet points with -, no numbered lists with 1. etc. Write everything as plain flowing text. For code, just write it directly without any surrounding backticks."
	if s := activeRoleSystem(); s != "" {
		systemPrompt = s
	}
	if cwd, err := os.Getwd(); err == nil {
		systemPrompt = instructions.AppendToSystemPrompt(systemPrompt, cwd)
	}

	userMsg := client.ChatMessage{Role: "user", Content: question}
	if len(imagePaths) > 0 {
		imgParts, err := buildImageParts(imagePaths)
		if err != nil {
			return err
		}
		userMsg.Parts = append([]client.ContentPart{{Type: "text", Text: question}}, imgParts...)
	}

	// With --session, carry prior context and persist the exchange.
	var messages []client.ChatMessage
	if sessionName != "" {
		prior, err := loadSession(sessionName)
		if err != nil {
			return err
		}
		if len(prior) == 0 {
			messages = []client.ChatMessage{{Role: "system", Content: systemPrompt}}
		} else {
			messages = prior
		}
		messages = append(messages, userMsg)
	} else {
		messages = []client.ChatMessage{
			{Role: "system", Content: systemPrompt},
			userMsg,
		}
	}

	fmt.Println() // Start on new line
	response, err := getAnswer(context.Background(), apiClient, messages, func(s string) { fmt.Print(answerText(s)) })
	fmt.Println() // End with newline

	// Cite the RAG sources that were retrieved for this answer.
	if len(ragSources) > 0 {
		fmt.Println()
		printInfo(fmt.Sprintf("Sources: %s\n", strings.Join(ragSources, ", ")))
	}

	// Persist the exchange to the session.
	if sessionName != "" && response != "" {
		messages = append(messages, client.ChatMessage{Role: "assistant", Content: response})
		if serr := saveSession(sessionName, cfg.Model, messages); serr != nil {
			printWarning("Could not save session: %v", serr)
		}
	}

	// Handle --copy flag
	if copyOutput && response != "" {
		fmt.Println()
		if err := copyToClipboard(response); err != nil {
			printWarning("Could not copy to clipboard: %v", err)
		} else {
			printSuccess("✓ Copied to clipboard")
		}
	}

	return err
}

// stdinStatFunc returns whether stdin is a pipe (can be overridden in tests)
var stdinStatFunc = func() bool {
	stat, err := os.Stdin.Stat()
	if err != nil || stat.Mode()&os.ModeCharDevice != 0 {
		return false
	}
	// Git Bash without a pseudo console: a pipe with a person at the other end.
	return !isatty.IsCygwinTerminal(os.Stdin.Fd())
}

// pipeNoteAfter is how long piped text may take before lt says that it waits.
const pipeNoteAfter = 3 * time.Second

// readInput returns the first argument, which the user typed, and what is
// piped in. They are kept apart because only typed text may name files to read
// with "@": a log or a diff is anybody's text.
func readInput(args []string, stdin io.Reader) (typed, piped string, err error) {
	if len(args) > 0 {
		typed = strings.TrimSpace(args[0])
	}
	if stdin == nil && stdinStatFunc() {
		stdin = os.Stdin
	}
	if stdin != nil {
		if typed != "" {
			// A program that starts lt can leave its end of the pipe open. Then
			// this waits forever, and nobody would know for what.
			note := time.AfterFunc(pipeNoteAfter, func() {
				_, _ = fmt.Fprintln(os.Stderr, "Note: waiting for the end of the piped text. Without any, run lt with an empty input (< /dev/null, or in PowerShell: $null | lt ...).")
			})
			defer note.Stop()
		}
		piped, err = readFromStdin(stdin)
	}
	return typed, piped, err
}

func joinInput(typed, piped string) string {
	return strings.TrimSpace(typed + "\n\n" + piped)
}

// getQuestion gets the question from args or, without one, from stdin. It is for
// commands that may still have to read an answer from stdin.
func getQuestion(args []string) (string, error) {
	// If argument provided, use it
	if len(args) > 0 {
		return args[0], nil
	}

	// If a test reader is set, use it
	if stdinForQuestion != nil {
		return readFromStdin(stdinForQuestion)
	}

	// Check if stdin has data (pipe)
	if stdinStatFunc() {
		// Data is being piped
		return readFromStdin(os.Stdin)
	}

	return "", nil
}

// readFromStdin reads all content from a reader
func readFromStdin(r io.Reader) (string, error) { return readFromReader(r) }
