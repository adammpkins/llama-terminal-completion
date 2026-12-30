package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// TestUndoListEmpty verifies that listing checkpoints in a directory with no
// checkpoints prints a helpful message.
func TestUndoListEmpty(t *testing.T) {
	// Use a temp directory as cwd.
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer func() { _ = os.Chdir(old) }()
	_ = os.Chdir(dir)

	mgr, err := newCheckpointManager()
	if err != nil {
		t.Fatalf("newCheckpointManager: %v", err)
	}
	buf := &bytesWriter{}
	printUndoList(buf, mgr)
	if !contains(buf.String(), "No checkpoints yet") {
		t.Errorf("expected 'No checkpoints yet' message, got: %s", buf.String())
	}
}

// TestUndoListWithCheckpoints verifies that captured checkpoints appear in the
// undo list output.
func TestUndoListWithCheckpoints(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer func() { _ = os.Chdir(old) }()
	_ = os.Chdir(dir)

	// Create a file so the checkpoint has something to capture.
	if err := os.WriteFile(filepath.Join(dir, "test.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := newCheckpointManager()
	if err != nil {
		t.Fatalf("newCheckpointManager: %v", err)
	}
	_, err = mgr.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	buf := &bytesWriter{}
	printUndoList(buf, mgr)
	if !contains(buf.String(), "turn 1") {
		t.Errorf("expected 'turn 1' in output, got: %s", buf.String())
	}
}

// TestSessionIDForCheckpoints verifies that the session identifier falls back
// to "default" when no session name is provided.
func TestSessionIDForCheckpoints(t *testing.T) {
	old := sessionName
	defer func() { sessionName = old }()
	sessionName = ""
	if got := sessionIDForCheckpoints(); got != "default" {
		t.Errorf("expected 'default', got %q", got)
	}

	sessionName = "my session"
	if got := sessionIDForCheckpoints(); got != "my session" {
		t.Errorf("expected 'my session', got %q", got)
	}
}

// checkpointCount returns how many checkpoints the manager lists.
func checkpointCount(t *testing.T, mgr *checkpoint.Manager) int {
	t.Helper()
	cps, err := mgr.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return len(cps)
}

// TestCheckpointEmitterCapturesLazily verifies that a read-only turn takes no
// snapshot at all, and that the snapshot is taken once, before the first
// mutating tool is announced to the frontend (and so before it runs).
func TestCheckpointEmitterCapturesLazily(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := checkpoint.NewManager(dir, "default")
	var seen []int // number of checkpoints at the moment each event is forwarded
	tr := newCheckpointEmitter(func(agent.Event) {
		seen = append(seen, checkpointCount(t, mgr))
	}, defaultToolRegistryForTest(), mgr)

	tr.emit(agentEvent(agent.EventToolRequested, "read_file", nil))
	tr.emit(agentEvent(agent.EventToolRequested, "no_such_tool", nil))
	tr.emit(agentEvent(agent.EventToolRequested, "write_file", nil))
	tr.emit(agentEvent(agent.EventToolRequested, "run_command", nil))
	tr.finish()

	want := []int{0, 0, 1, 1}
	if len(seen) != len(want) {
		t.Fatalf("forwarded %d events, want %d", len(seen), len(want))
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("checkpoints at event %d = %d, want %d", i, seen[i], want[i])
		}
	}
	if got := checkpointCount(t, mgr); got != 1 {
		t.Errorf("checkpoints after finish = %d, want 1", got)
	}
}

// TestCheckpointEmitterWithoutManager verifies checkpointing is best-effort.
func TestCheckpointEmitterWithoutManager(t *testing.T) {
	forwarded := 0
	tr := newCheckpointEmitter(func(agent.Event) { forwarded++ }, defaultToolRegistryForTest(), nil)
	tr.emit(agentEvent(agent.EventToolRequested, "write_file", nil))
	tr.finish()
	if forwarded != 1 {
		t.Errorf("forwarded = %d, want 1", forwarded)
	}
	newCheckpointEmitter(nil, defaultToolRegistryForTest(), nil).emit(agentEvent(agent.EventStarted, "", nil))
}

// TestUndoRestoreIsUndoable verifies that restoring first saves the current
// state, so the restore itself can be undone.
func TestUndoRestoreIsUndoable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "f.txt")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(s string) {
		t.Helper()
		if got, _ := os.ReadFile(path); string(got) != s {
			t.Errorf("f.txt = %q, want %q", got, s)
		}
	}
	write("v0")
	mgr := checkpoint.NewManager(dir, "default")
	if _, err := mgr.Capture(); err != nil {
		t.Fatal(err)
	}
	write("agent")
	if err := runUndoRestore(undoRestoreCmd, []string{"last"}); err != nil {
		t.Fatal(err)
	}
	expect("v0")
	if got := checkpointCount(t, mgr); got != 2 {
		t.Fatalf("checkpoints = %d, want 2 (the turn and the pre-restore state)", got)
	}
	if err := runUndoRestore(undoRestoreCmd, []string{"2"}); err != nil {
		t.Fatal(err)
	}
	expect("agent")
}

// A restore that cannot find its target must not leave a stray checkpoint.
func TestUndoRestoreUnknownTurn(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	mgr := checkpoint.NewManager(dir, "default")
	if _, err := mgr.Capture(); err != nil {
		t.Fatal(err)
	}
	if err := runUndoRestore(undoRestoreCmd, []string{"99"}); err == nil {
		t.Fatal("expected an error for an unknown turn")
	}
	if got := checkpointCount(t, mgr); got != 1 {
		t.Errorf("checkpoints = %d, want 1", got)
	}
}

func TestUndoRestoreHelpWarnsAboutNewFiles(t *testing.T) {
	help := strings.ToLower(undoRestoreCmd.Long)
	for _, want := range []string{"delete", "created after", "history", "undo restore"} {
		if !strings.Contains(help, want) {
			t.Errorf("undo restore help does not mention %q:\n%s", want, undoRestoreCmd.Long)
		}
	}
}

// The per-task metrics row is not a tool call: counting it would hide the
// "model did not call any tools" warning.
func TestIsToolInvocation(t *testing.T) {
	if isToolInvocation(agent.AuditEntry{Tool: "task_metrics", Decision: "executed"}) {
		t.Error("task_metrics counted as a tool call")
	}
	if !isToolInvocation(agent.AuditEntry{Tool: "read_file", Decision: "executed"}) {
		t.Error("read_file not counted as a tool call")
	}
}

// --- Helpers ---

// bytesWriter is a simple buffer that implements io.Writer and allows
// substring checks.
type bytesWriter struct {
	data []byte
}

func (b *bytesWriter) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *bytesWriter) String() string {
	return string(b.data)
}

func contains(s, substr string) bool {
	return strings.Contains(s, substr)
}

func agentEvent(kind agent.EventKind, tool string, args json.RawMessage) agent.Event {
	return agent.Event{
		Kind:    kind,
		Tool:    tool,
		RawArgs: args,
	}
}

func defaultToolRegistryForTest() *tools.Registry {
	ws := &tools.Workspace{Root: "."}
	return tools.DefaultRegistry(ws, nil)
}

// In a folder that is too big to copy the turn goes on, and the user hears
// once that there is no undo.
func TestCheckpointEmitterSaysUndoIsOff(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mgr := checkpoint.NewManager(dir, "default")
	mgr.MaxFiles = 1
	var notices []string
	calls := 0
	inner := func(e agent.Event) {
		if e.Kind == agent.EventNotice {
			notices = append(notices, e.Token)
		} else {
			calls++
		}
	}
	for range 2 {
		tr := newCheckpointEmitter(inner, defaultToolRegistryForTest(), mgr)
		tr.emit(agentEvent(agent.EventToolRequested, "write_file", nil))
		tr.finish()
	}
	if calls != 2 || len(notices) != 1 || !strings.Contains(notices[0], "too big") {
		t.Errorf("%d calls, notices %q", calls, notices)
	}
}
