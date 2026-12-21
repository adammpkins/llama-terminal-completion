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

// TestCheckpointEmitterTracksMutation verifies that the emitter correctly
// flags a turn as mutated when a RiskWrite tool is invoked.
func TestCheckpointEmitterTracksMutation(t *testing.T) {
	reg := defaultToolRegistryForTest()
	emit := &bytesWriter{}
	inner := plainAgentPrinter(emit)
	tr := &checkpointEmitter{inner: inner, registry: reg, turn: 1}

	// Simulate an EventToolRequested for write_file (RiskWrite).
	tr.emit(agentEvent(agent.EventToolRequested, "write_file", nil))

	if !tr.mutated {
		t.Error("expected turn to be marked as mutated for write_file")
	}

	// Simulate an EventToolRequested for read_file (RiskRead).
	tr2 := &checkpointEmitter{inner: plainAgentPrinter(&bytesWriter{}), registry: reg, turn: 2}
	tr2.emit(agentEvent(agent.EventToolRequested, "read_file", nil))
	if tr2.mutated {
		t.Error("expected turn to NOT be marked as mutated for read_file")
	}
}

// TestMaybeKeepDeletesNonMutating verifies that a non-mutating turn's
// checkpoint is deleted.
func TestMaybeKeepDeletesNonMutating(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer func() { _ = os.Chdir(old) }()
	_ = os.Chdir(dir)

	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := checkpoint.NewManager(dir, "default")
	cp, err := mgr.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	// Non-mutating turn: Delete should remove the checkpoint.
	tr := &checkpointEmitter{inner: nil, registry: defaultToolRegistryForTest(), turn: cp.Turn}
	maybeKeep(tr, mgr)

	cps, _ := mgr.List()
	if len(cps) != 0 {
		t.Errorf("expected 0 checkpoints after delete, got %d", len(cps))
	}
}

// TestMaybeKeepPrunesMutating verifies that a mutating turn triggers pruning
// (keeping the checkpoint).
func TestMaybeKeepPrunesMutating(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer func() { _ = os.Chdir(old) }()
	_ = os.Chdir(dir)

	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := checkpoint.NewManager(dir, "default")
	cp, err := mgr.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	// Mutating turn: checkpoint should be kept.
	tr := &checkpointEmitter{
		inner:    nil,
		registry: defaultToolRegistryForTest(),
		turn:     cp.Turn,
		mutated:  true,
	}
	maybeKeep(tr, mgr)

	cps, _ := mgr.List()
	if len(cps) != 1 {
		t.Errorf("expected 1 checkpoint after keep, got %d", len(cps))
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
