package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/memory"
	"github.com/spf13/cobra"
)

// memorySearchLimit caps how many notes 'lt memory search' shows.
const memorySearchLimit = 20

var (
	memoryJSON bool
	memoryKind string
	memoryYes  bool
)

// memoryConfirm asks a yes/no question on the terminal and reports the
// answer. Tests replace it with a canned reply.
var memoryConfirm = func(question string) bool {
	fmt.Print(question)
	var line string
	_, _ = fmt.Fscanln(os.Stdin, &line)
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

var memoryCmd = &cobra.Command{
	Use:   "memory",
	Short: "Show and manage the notes lt keeps about this project",
	Long: `Manage the notes lt keeps about this project: decisions, durable facts,
open tasks and fixes. Notes live in your config folder, never in the
repository, and are shown to the model at the start of agent runs.

Examples:
  lt memory                    # List the project's notes
  lt memory add "We use tabs"  # Add a decision
  lt memory search windows     # Find notes matching a query
  lt memory forget a1b2c3d4    # Remove one note (unique prefixes work)
  lt memory clear --yes        # Remove every note`,
	Args: cobra.NoArgs,
	RunE: runMemoryList,
}

var memoryListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the project's notes, newest first",
	Args:  cobra.NoArgs,
	RunE:  runMemoryList,
}

var memoryAddCmd = &cobra.Command{
	Use:   "add <text>",
	Short: "Add a note (kinds: decision, fact, task, session, fix)",
	Args:  cobra.ExactArgs(1),
	RunE:  runMemoryAdd,
}

var memorySearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Find the notes that match a query, best matches first",
	Args:  cobra.ExactArgs(1),
	RunE:  runMemorySearch,
}

var memoryForgetCmd = &cobra.Command{
	Use:   "forget <id>",
	Short: "Remove one note by id (unique prefixes accepted)",
	Args:  cobra.ExactArgs(1),
	RunE:  runMemoryForget,
}

var memoryClearCmd = &cobra.Command{
	Use:   "clear",
	Short: "Remove every note (asks first; --yes skips the question)",
	Args:  cobra.NoArgs,
	RunE:  runMemoryClear,
}

var memoryPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the path of this project's store file",
	Args:  cobra.NoArgs,
	RunE:  runMemoryPath,
}

func init() {
	memoryListCmd.Flags().BoolVar(&memoryJSON, "json", false, "print the notes as JSON")
	memoryAddCmd.Flags().StringVar(&memoryKind, "kind", "decision", "kind of the note: decision, fact, task, session or fix")
	memoryClearCmd.Flags().BoolVarP(&memoryYes, "yes", "y", false, "do not ask for confirmation")
	memoryCmd.AddCommand(memoryListCmd, memoryAddCmd, memorySearchCmd, memoryForgetCmd, memoryClearCmd, memoryPathCmd)
	rootCmd.AddCommand(memoryCmd)
}

// openMemoryStore opens the store of the project around the current folder:
// the top of the git repository when inside one, the folder itself otherwise.
func openMemoryStore(cmd *cobra.Command) (*memory.Store, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	store, err := memory.Open(memoryRoot(cmd.Context(), cwd))
	if err != nil {
		return nil, fmt.Errorf("open memory store: %w", err)
	}
	return store, nil
}

// memoryLine renders one note on a single line: short id, kind, date and text.
func memoryLine(e memory.Entry) string {
	return fmt.Sprintf("%s  %-8s  %s  %s", e.ID[:8], e.Kind, e.UpdatedAt.Format("2006-01-02"), e.Text)
}

// runMemoryList lists the project's notes, newest first, or explains where
// notes come from when the store is empty.
func runMemoryList(cmd *cobra.Command, _ []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	es := store.List()
	if es == nil {
		es = []memory.Entry{}
	}
	if len(es) == 0 && !memoryJSON {
		_, _ = fmt.Fprintln(w, "No notes yet.")
		_, _ = fmt.Fprintln(w, "Add one with 'lt memory add \"text\"'; agent runs add their own with the remember tool.")
		return nil
	}
	if memoryJSON {
		data, err := json.MarshalIndent(es, "", "  ")
		if err != nil {
			return fmt.Errorf("encode notes: %w", err)
		}
		_, _ = fmt.Fprintln(w, string(data))
		return nil
	}
	for _, e := range es {
		_, _ = fmt.Fprintln(w, memoryLine(e))
	}
	return nil
}

// runMemoryAdd stores one note, saying so when secrets were redacted from the
// text or an identical note was already known.
func runMemoryAdd(cmd *cobra.Command, args []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	e, created, err := store.Add(memory.Kind(memoryKind), args[0], "user")
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if memory.Redact(args[0]) != args[0] {
		_, _ = fmt.Fprintln(w, "Warning: the text contained a secret and was redacted.")
	}
	if created {
		_, _ = fmt.Fprintf(w, "Added %s [%s]: %s\n", e.ID[:8], e.Kind, e.Text)
	} else {
		_, _ = fmt.Fprintf(w, "Already known, refreshed %s [%s]: %s\n", e.ID[:8], e.Kind, e.Text)
	}
	return nil
}

// runMemorySearch prints the notes that match the query, best matches first.
func runMemorySearch(cmd *cobra.Command, args []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	hits := store.Search(args[0], memorySearchLimit)
	if len(hits) == 0 {
		_, _ = fmt.Fprintf(w, "No notes match %q.\n", args[0])
		return nil
	}
	for _, e := range hits {
		_, _ = fmt.Fprintln(w, memoryLine(e))
	}
	return nil
}

// runMemoryForget removes the note whose id starts with the given prefix; the
// prefix must name exactly one note.
func runMemoryForget(cmd *cobra.Command, args []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	prefix := strings.ToLower(strings.TrimSpace(args[0]))
	if prefix == "" {
		return fmt.Errorf("an id is needed; `lt memory` lists them")
	}
	es := store.List()
	var target *memory.Entry
	for i := range es {
		if !strings.HasPrefix(es[i].ID, prefix) {
			continue
		}
		if target != nil {
			return fmt.Errorf("ambiguous id prefix %q: matches %s and %s", args[0], target.ID[:8], es[i].ID[:8])
		}
		target = &es[i]
	}
	if target == nil {
		return fmt.Errorf("no memory entry with id %q", args[0])
	}
	if err := store.Forget(target.ID); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forgot %s [%s]: %s\n", target.ID[:8], target.Kind, target.Text)
	return nil
}

// runMemoryClear removes every note after asking, unless --yes was given.
func runMemoryClear(cmd *cobra.Command, _ []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	n := len(store.List())
	if n == 0 {
		_, _ = fmt.Fprintln(w, "No notes to clear.")
		return nil
	}
	if !memoryYes && !memoryConfirm(fmt.Sprintf("Remove all %d notes? [y/N]: ", n)) {
		_, _ = fmt.Fprintln(w, "Kept the notes.")
		return nil
	}
	if err := os.Remove(store.Path()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove memory file: %w", err)
	}
	_, _ = fmt.Fprintf(w, "Cleared %d notes.\n", n)
	return nil
}

// runMemoryPath prints the full path of this project's store file.
func runMemoryPath(cmd *cobra.Command, _ []string) error {
	store, err := openMemoryStore(cmd)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), store.Path())
	return nil
}
