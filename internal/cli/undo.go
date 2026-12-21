package cli

import (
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

// checkpointEmitter wraps an agent Emit func and tracks whether any tool with
// Risk >= RiskWrite was invoked during the turn. The 'turn' field holds the
// checkpoint number captured before the turn so it can be discarded if the turn
// was non-mutating.
type checkpointEmitter struct {
	inner    func(agent.Event)
	registry *tools.Registry
	mutated  bool
	turn     int
}

// emit wraps the original Emit callback, inspecting tool-requested events to
// detect mutating tool calls.
func (e *checkpointEmitter) emit(ev agent.Event) {
	if ev.Kind == agent.EventToolRequested {
		if tool, ok := e.registry.Get(ev.Tool); ok {
			if tool.Risk() >= tools.RiskWrite {
				e.mutated = true
			}
		}
	}
	if e.inner != nil {
		e.inner(ev)
	}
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

// newCheckpointManager builds a checkpoint.Manager rooted at the current working
// directory using the resolved session id.
func newCheckpointManager() (*checkpoint.Manager, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("cannot determine working directory: %w", err)
	}
	return checkpoint.NewManager(cwd, sessionIDForCheckpoints()), nil
}

// capturePreTurn captures a checkpoint before the turn starts. It returns the
// turn number and a nil error if a checkpoint was created, or 0 and a nil error
// if checkpointing is disabled (e.g. capture failed because the directory is
// not writable). The caller wraps the Emit callback and calls maybeKeep after.
func capturePreTurn(reg *tools.Registry, emit func(agent.Event)) (*checkpointEmitter, *checkpoint.Manager, error) {
	mgr, err := newCheckpointManager()
	if err != nil {
		// Can't create manager — return a no-op tracker so callers can proceed.
		return &checkpointEmitter{inner: emit, registry: reg, turn: 0}, nil, nil
	}
	cp, cerr := mgr.Capture()
	if cerr != nil || cp == nil {
		// Checkpointing is best-effort — don't block the agent if it fails.
		return &checkpointEmitter{inner: emit, registry: reg, turn: 0}, mgr, nil
	}
	tr := &checkpointEmitter{inner: emit, registry: reg, turn: cp.Turn}
	return tr, mgr, nil
}

// maybeKeep decides after a turn whether to keep or discard the pre-turn
// checkpoint. It prunes to MaxRetention if the turn was mutating, or deletes
// the checkpoint if not.
func maybeKeep(tr *checkpointEmitter, mgr *checkpoint.Manager) {
	if tr == nil || tr.turn == 0 {
		return
	}
	if tr.mutated {
		_ = mgr.Prune(checkpoint.MaxRetention)
		return
	}
	_ = mgr.Delete(tr.turn)
}

// ---------------------------------------------------------------------------
// lt undo command
// ---------------------------------------------------------------------------

var undoCmd = &cobra.Command{
	Use:   "undo",
	Short: "List and restore working-tree checkpoints (undo)",
	Long: `List and restore checkpoints captured by agentic turns. Each mutating
turn is automatically snapshotted so you can undo back to before it.

Examples:
  lt undo                # List available checkpoints
  lt undo restore 2      # Restore the working tree to turn 2
  lt undo restore last   # Restore to the most recent checkpoint`,
	RunE: runUndoList,
}

var undoRestoreCmd = &cobra.Command{
	Use:   "restore <turn|last>",
	Short: "Restore the working tree to a checkpoint",
	Args:  cobra.ExactArgs(1),
	RunE:  runUndoRestore,
}

func init() {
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
	if len(cps) == 0 {
		fmt.Println("No checkpoints yet. Run `lt agent` or `lt chat --agent` to start.")
		return nil
	}
	fmt.Printf("Checkpoints for session %q (%s backend):\n\n", mgr.SessionID, cps[0].Backend)
	for _, c := range cps {
		fmt.Printf("  turn %d  %s  %s\n", c.Turn, c.Timestamp.Format("2006-01-02 15:04"), c.Ref[:min(12, len(c.Ref))])
	}
	fmt.Println()
	fmt.Println("To restore: lt undo restore <turn>  (or 'last' for the most recent)")
	return nil
}

// runUndoRestore restores a checkpoint by turn number or "last".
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

	fmt.Printf("Restoring to turn %d (backend: %s)...\n", target, cps[0].Backend)
	if err := mgr.Restore(target); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	fmt.Println("✓ Working tree restored to checkpoint.")
	return nil
}

// min returns the smaller of two ints (Go 1.21+ has builtin, but keep local for clarity).
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
