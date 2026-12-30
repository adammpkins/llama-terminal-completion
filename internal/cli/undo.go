package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/spf13/cobra"
)

// checkpointEmitter wraps an agent Emit func and takes the working-tree
// snapshot lazily: once per turn, just before the first tool with
// Risk >= RiskWrite is announced. Read-only turns leave no snapshot behind.
type checkpointEmitter struct {
	inner    func(agent.Event)
	registry *tools.Registry
	mgr      *checkpoint.Manager
	captured bool // a Capture was attempted this turn (never retried)
}

// newCheckpointEmitter builds an emitter that snapshots the working tree
// before the first mutating tool of a turn. inner and mgr may be nil, in
// which case checkpointing is skipped.
func newCheckpointEmitter(inner func(agent.Event), registry *tools.Registry, mgr *checkpoint.Manager) *checkpointEmitter {
	return &checkpointEmitter{inner: inner, registry: registry, mgr: mgr}
}

// emit forwards an event to inner. When the event announces a registered tool
// with Risk >= RiskWrite and no capture was attempted in this turn yet, it
// takes the snapshot first. The agent emits EventToolRequested synchronously
// before it asks for confirmation and before it runs the tool, so the
// snapshot always holds the state before the change. A failed capture does not
// stop the turn and is not retried in it, but the user is told once that there
// is no undo.
func (e *checkpointEmitter) emit(ev agent.Event) {
	if ev.Kind == agent.EventToolRequested && !e.captured && e.mgr != nil && e.registry != nil {
		if tool, ok := e.registry.Get(ev.Tool); ok && tool.Risk() >= tools.RiskWrite {
			e.captured = true
			if _, err := e.mgr.Capture(); err != nil && !e.mgr.OffSaid && e.inner != nil {
				e.mgr.OffSaid = true
				e.inner(agent.Event{Kind: agent.EventNotice, Token: undoOffNotice(err)})
			}
		}
	}
	if e.inner != nil {
		e.inner(ev)
	}
}

// undoOffNotice says that a turn cannot be undone, and why.
func undoOffNotice(err error) string {
	why := fmt.Sprintf("the copy of the folder failed: %v", err)
	switch {
	case errors.Is(err, checkpoint.ErrHome):
		why = checkpoint.ErrHome.Error()
	case errors.Is(err, checkpoint.ErrTooBig):
		why = checkpoint.ErrTooBig.Error()
	}
	return "Undo is off here: " + why + ". Start in a project folder, or run git init in this one, to have it."
}

// finish prunes old checkpoints if one was captured this turn. Safe with a
// nil receiver or a nil manager.
func (e *checkpointEmitter) finish() {
	if e == nil || e.mgr == nil || !e.captured {
		return
	}
	_ = e.mgr.Prune(checkpoint.MaxRetention)
}

// printUndoList renders the checkpoint list to a writer (for the /undo REPL command).
func printUndoList(w io.Writer, mgr *checkpoint.Manager) {
	if mgr == nil {
		_, _ = fmt.Fprintln(w, "Checkpoints are not available in this context.")
		return
	}
	cps, err := mgr.List()
	if err != nil {
		_, _ = fmt.Fprintf(w, "Error listing checkpoints: %v\n", err)
		return
	}
	if len(cps) == 0 {
		_, _ = fmt.Fprintln(w, "No checkpoints yet.")
		return
	}
	_, _ = fmt.Fprintf(w, "Checkpoints (session %q):\n", mgr.SessionID)
	for _, c := range cps {
		_, _ = fmt.Fprintf(w, "  turn %d  %s  %s\n", c.Turn, c.Timestamp.Format("2006-01-02 15:04"), c.Ref[:min(12, len(c.Ref))])
	}
}

// sessionIDForCheckpoints resolves the session identifier to use for checkpoints.
// For --session runs it's the sanitized session name; otherwise "default".
func sessionIDForCheckpoints() string {
	if sessionName != "" {
		return sanitizeFilename(sessionName)
	}
	return "default"
}

// undoCommand is the command line that restores a turn of the current session.
func undoCommand(turn string) string {
	line := "lt undo restore " + turn
	if sessionName != "" {
		line += fmt.Sprintf(" --session %q", sessionName)
	}
	return line
}

// newCheckpointManager builds a checkpoint.Manager rooted at the current working
// directory using the resolved session id.
func newCheckpointManager() (*checkpoint.Manager, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("cannot determine working directory: %w", err)
	}
	return checkpoint.NewManager(cwd, sessionIDForCheckpoints()), nil
}

// ---------------------------------------------------------------------------
// lt undo command
// ---------------------------------------------------------------------------

var undoCmd = &cobra.Command{
	Use:   "undo",
	Short: "List and restore working-tree checkpoints (undo)",
	Long: `List and restore checkpoints captured by agentic turns. A checkpoint is
taken just before the first change of a turn, so you can undo back to the
state before that turn's edits. Turns that change nothing leave no
checkpoint behind.

Examples:
  lt undo                # List available checkpoints
  lt undo restore 2      # Restore the working tree to turn 2
  lt undo restore last   # Restore to the most recent checkpoint

Runs with --session keep their checkpoints under that name:
  lt undo --session work
  lt undo restore last --session work`,
	RunE: runUndoList,
}

var undoRestoreCmd = &cobra.Command{
	Use:   "restore <turn|last>",
	Short: "Restore the working tree to a checkpoint",
	Long: `Restore the working tree to a checkpoint.

What happens:
  - Files changed since the checkpoint are put back to their saved state.
  - Files created after the checkpoint are deleted.
  - Git history, branches and staged changes are not touched.
  - Ignored files and folders (node_modules, build output, ...) are not
    saved or restored.

Your current state is saved first, so a restore can be undone with
'lt undo restore <N>', where N is printed after the restore.`,
	Args: cobra.ExactArgs(1),
	RunE: runUndoRestore,
}

func init() {
	undoCmd.PersistentFlags().StringVar(&sessionName, "session", "", "Undo the turns of this session")
	undoCmd.AddCommand(undoRestoreCmd)
	rootCmd.AddCommand(undoCmd)
}

// runUndoList lists checkpoints for the current session.
func runUndoList(cmd *cobra.Command, _ []string) error {
	mgr, err := newCheckpointManager()
	if err != nil {
		return err
	}
	cps, err := mgr.List()
	if err != nil {
		return fmt.Errorf("list checkpoints: %w", err)
	}
	others := mgr.OtherSessions()
	if len(cps) == 0 {
		if len(others) == 0 {
			fmt.Println("No checkpoints yet. Run `lt agent` or `lt chat --agent` to start.")
		} else {
			fmt.Printf("No checkpoints for session %q.\n", mgr.SessionID)
			printOtherSessions(others)
		}
		return nil
	}
	fmt.Printf("Checkpoints for session %q (%s backend):\n\n", mgr.SessionID, cps[0].Backend)
	for _, c := range cps {
		fmt.Printf("  turn %d  %s  %s\n", c.Turn, c.Timestamp.Format("2006-01-02 15:04"), c.Ref[:min(12, len(c.Ref))])
	}
	fmt.Println()
	fmt.Printf("To restore: %s  (or 'last' for the most recent)\n", undoCommand("<turn>"))
	printOtherSessions(others)
	return nil
}

// printOtherSessions names the sessions whose checkpoints are not listed.
func printOtherSessions(names []string) {
	if len(names) > 0 {
		fmt.Printf("Sessions with checkpoints in this folder: %s. List them with: lt undo --session <name>\n", strings.Join(names, ", "))
	}
}

// runUndoRestore restores a checkpoint by turn number or "last". It saves the
// current state as a new checkpoint first, so the restore itself can be
// undone with 'lt undo restore <N>'.
func runUndoRestore(cmd *cobra.Command, args []string) error {
	mgr, err := newCheckpointManager()
	if err != nil {
		return err
	}
	cps, err := mgr.List()
	if err != nil {
		return fmt.Errorf("list checkpoints: %w", err)
	}
	if len(cps) == 0 {
		return fmt.Errorf("no checkpoints available")
	}

	var target int
	which := args[0]
	switch which {
	case "last":
		target = cps[0].Turn // already sorted newest-first
	default:
		n, err := strconv.Atoi(strings.TrimSpace(which))
		if err != nil {
			return fmt.Errorf("invalid turn number %q: %w", which, err)
		}
		target = n
	}

	// Resolve the target before writing anything.
	var backend checkpoint.Backend
	found := false
	for _, c := range cps {
		if c.Turn == target {
			backend = c.Backend
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("no checkpoint found for turn %d", target)
	}

	// Save the current state first so this restore can be undone.
	mgr.NoLimit = true // the user asked, and restoring without it could lose work
	saved, err := mgr.Capture()
	if err != nil {
		return fmt.Errorf("save current state: %w", err)
	}

	fmt.Printf("Restoring to turn %d (backend: %s)...\n", target, backend)
	if err := mgr.Restore(target); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	fmt.Println("✓ Working tree restored to checkpoint.")
	fmt.Printf("To undo this restore: %s\n", undoCommand(strconv.Itoa(saved.Turn)))
	return nil
}
