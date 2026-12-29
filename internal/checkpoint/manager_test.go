package checkpoint

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// gitAvailable reports whether git is usable in the test environment.
func gitAvailable(t *testing.T) bool {
	t.Helper()
	cmd := exec.Command("git", "--version")
	if err := cmd.Run(); err != nil {
		return false
	}
	return true
}

// initGitRepo creates a temporary git repo and returns its path.
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, out)
	}
	// Configure git identity so commits work.
	cmd = exec.Command("git", "config", "user.email", "test@test.com")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatalf("git config email failed: %v", err)
	}
	cmd = exec.Command("git", "config", "user.name", "Test")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatalf("git config name failed: %v", err)
	}
	return dir
}

// writeFile creates a file with content at dir/rel, creating parent dirs.
func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// readAllFile reads the entire content of a file, normalizing line endings to
// \n so tests are platform-independent (git may restore CRLF on Windows).
func readAllFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// ---- Git shadow-ref tests ----

func TestCaptureGitAndRestore(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	writeFile(t, root, "a.txt", "hello\n")
	writeFile(t, root, "b.txt", "world\n")

	m := NewManager(root, "test-session")

	// Capture turn 1 — includes the initial files.
	cp, err := m.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if cp.Backend != BackendGit {
		t.Fatalf("expected git backend, got %s", cp.Backend)
	}
	if cp.Turn != 1 {
		t.Fatalf("expected turn 1, got %d", cp.Turn)
	}

	// Modify and add files.
	writeFile(t, root, "a.txt", "modified\n")
	writeFile(t, root, "b.txt", "changed\n")
	writeFile(t, root, "c.txt", "new\n")
	// Delete a file.
	if err := os.Remove(filepath.Join(root, "b.txt")); err != nil {
		t.Fatal(err)
	}

	// Restore to turn 1 — should undo modifications, re-add deleted file,
	// and remove new files.
	if err := m.Restore(1); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// c.txt should be removed (it didn't exist in checkpoint).
	if _, err := os.Stat(filepath.Join(root, "c.txt")); !os.IsNotExist(err) {
		t.Errorf("expected c.txt to be removed after restore, got err=%v", err)
	}
	// b.txt should be restored.
	content := readAllFile(t, filepath.Join(root, "b.txt"))
	if content != "world\n" {
		t.Errorf("expected b.txt to be 'world\\n', got %q", content)
	}
	// a.txt should be reverted.
	content = readAllFile(t, filepath.Join(root, "a.txt"))
	if content != "hello\n" {
		t.Errorf("expected a.txt to be 'hello\\n', got %q", content)
	}
}

func TestGitMultipleCheckpoints(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	m := NewManager(root, "sess")

	// Turn 1
	writeFile(t, root, "x.txt", "v1\n")
	cp1, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if cp1.Turn != 1 {
		t.Fatalf("expected turn 1, got %d", cp1.Turn)
	}

	// Turn 2
	writeFile(t, root, "x.txt", "v2\n")
	writeFile(t, root, "y.txt", "y\n")
	cp2, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if cp2.Turn != 2 {
		t.Fatalf("expected turn 2, got %d", cp2.Turn)
	}

	// Turn 3
	writeFile(t, root, "z.txt", "z\n")
	cp3, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if cp3.Turn != 3 {
		t.Fatalf("expected turn 3, got %d", cp3.Turn)
	}

	// List should show 3 checkpoints, newest first.
	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 3 {
		t.Fatalf("expected 3 checkpoints, got %d", len(cps))
	}
	if cps[0].Turn != 3 || cps[1].Turn != 2 || cps[2].Turn != 1 {
		t.Errorf("expected order 3,2,1 got %d,%d,%d", cps[0].Turn, cps[1].Turn, cps[2].Turn)
	}

	// Restore to turn 1 and verify.
	if err := m.Restore(1); err != nil {
		t.Fatal(err)
	}
	content := readAllFile(t, filepath.Join(root, "x.txt"))
	if content != "v1\n" {
		t.Errorf("expected x.txt='v1\n', got %q", content)
	}
}

func TestGitShadowRefNaming(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	writeFile(t, root, "a.txt", "data\n")
	m := NewManager(root, "my-session")

	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	expectedRef := "refs/lt/checkpoints/my-session/turn-1"
	// Verify the shadow ref was created.
	out, err := exec.Command("git", "-C", root, "rev-parse", expectedRef).Output()
	if err != nil {
		t.Fatalf("shadow ref %s not found: %v\n%s", expectedRef, err, out)
	}
	if strings.TrimSpace(string(out)) != cp.Ref {
		t.Errorf("ref hash mismatch: got %s want %s", strings.TrimSpace(string(out)), cp.Ref)
	}
}

func TestGitRestoreDeletion(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	writeFile(t, root, "keep.txt", "keep\n")
	writeFile(t, root, "temp.txt", "temp\n")

	m := NewManager(root, "del-test")

	// Checkpoint 1 has both files.
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}

	// Delete temp.txt and checkpoint again.
	if err := os.Remove(filepath.Join(root, "temp.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}

	// Restore to turn 1 — temp.txt should come back.
	if err := m.Restore(1); err != nil {
		t.Fatal(err)
	}
	content := readAllFile(t, filepath.Join(root, "temp.txt"))
	if content != "temp\n" {
		t.Errorf("expected temp.txt restored, got %q", content)
	}
}

// ---- Sidecar tests ----

func TestCaptureSidecarAndRestore(t *testing.T) {
	dir := t.TempDir() // Not a git repo → sidecar path
	writeFile(t, dir, "a.txt", "hello\n")
	writeFile(t, dir, "sub/b.txt", "world\n")

	m := NewManager(dir, "sidecar-session")

	cp, err := m.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if cp.Backend != BackendSidecar {
		t.Fatalf("expected sidecar backend, got %s", cp.Backend)
	}
	if cp.Turn != 1 {
		t.Fatalf("expected turn 1, got %d", cp.Turn)
	}

	// Modify and add files.
	writeFile(t, dir, "a.txt", "changed\n")
	writeFile(t, dir, "sub/b.txt", "edited\n")
	writeFile(t, dir, "sub/c.txt", "new\n")
	if err := os.Remove(filepath.Join(dir, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}

	// Restore — should undo modifications, restore deleted files, remove new files.
	if err := m.Restore(1); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// New file should be gone.
	if _, err := os.Stat(filepath.Join(dir, "sub", "c.txt")); !os.IsNotExist(err) {
		t.Errorf("expected c.txt removed, got err=%v", err)
	}
	// b.txt should be restored.
	content := readAllFile(t, filepath.Join(dir, "sub", "b.txt"))
	if content != "world\n" {
		t.Errorf("expected b.txt='world\\n', got %q", content)
	}
	// a.txt should be reverted.
	content = readAllFile(t, filepath.Join(dir, "a.txt"))
	if content != "hello\n" {
		t.Errorf("expected a.txt='hello\\n', got %q", content)
	}
}

func TestSidecarMultipleCheckpoints(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "multi")

	writeFile(t, dir, "x.txt", "v1\n")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}

	writeFile(t, dir, "x.txt", "v2\n")
	writeFile(t, dir, "y.txt", "y\n")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}

	writeFile(t, dir, "z.txt", "z\n")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}

	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 3 {
		t.Fatalf("expected 3 checkpoints, got %d", len(cps))
	}
	if cps[0].Turn != 3 || cps[1].Turn != 2 || cps[2].Turn != 1 {
		t.Errorf("expected order 3,2,1 got %d,%d,%d", cps[0].Turn, cps[1].Turn, cps[2].Turn)
	}

	// Restore to turn 1.
	if err := m.Restore(1); err != nil {
		t.Fatal(err)
	}
	// y.txt and z.txt should be removed.
	for _, name := range []string{"y.txt", "z.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("expected %s removed after restore", name)
		}
	}
	content := readAllFile(t, filepath.Join(dir, "x.txt"))
	if content != "v1\n" {
		t.Errorf("expected x.txt='v1\\n', got %q", content)
	}
}

func TestSidecarIgnoreList(t *testing.T) {
	dir := t.TempDir()
	// Create files in directories that should be ignored.
	writeFile(t, dir, ".git/HEAD", "git-data\n")
	writeFile(t, dir, "node_modules/pkg.js", "js\n")
	writeFile(t, dir, ".DS_Store", "mac\n")
	writeFile(t, dir, ".venv/script.py", "py\n")
	writeFile(t, dir, "__pycache__/cache.pyc", "pyc\n")
	// Also create a normal file that should be captured.
	writeFile(t, dir, "tracked.txt", "normal\n")

	m := NewManager(dir, "ignore-test")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}

	// Verify manifest does not include ignored files.
	manifestPath := filepath.Join(mustSidecarRoot(t, dir, "ignore-test"), "turn-1", "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), ".git") {
		t.Errorf("manifest should not contain .git files:\n%s", data)
	}
	if strings.Contains(string(data), "node_modules") {
		t.Errorf("manifest should not contain node_modules files")
	}
	if strings.Contains(string(data), ".DS_Store") {
		t.Errorf("manifest should not contain .DS_Store")
	}
	if strings.Contains(string(data), "__pycache__") {
		t.Errorf("manifest should not contain __pycache__")
	}
	if strings.Contains(string(data), ".venv") {
		t.Errorf("manifest should not contain .venv files")
	}
	if strings.Contains(string(data), "tracked.txt") == false {
		t.Errorf("manifest should contain tracked.txt")
	}
	_ = cp
}

func TestSidecarIgnoresItsOwnStore(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "self-ignore")
	writeFile(t, dir, "data.txt", "data\n")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}
	// Verify the .lt directory is not in the manifest.
	manifestPath := filepath.Join(mustSidecarRoot(t, dir, "self-ignore"), "turn-1", "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), ".lt") {
		t.Errorf("manifest should not contain .lt files:\n%s", data)
	}
}

// ---- Retention / pruning tests ----

func TestPruneGit(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	m := NewManager(root, "prune-test")

	// Create 5 checkpoints.
	for i := 0; i < 5; i++ {
		writeFile(t, root, "file.txt", "content-"+string(rune('A'+i)))
		if _, err := m.Capture(); err != nil {
			t.Fatal(err)
		}
	}

	// Prune to keep 2 most recent.
	if err := m.Prune(2); err != nil {
		t.Fatal(err)
	}

	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 2 {
		t.Fatalf("expected 2 checkpoints after prune, got %d", len(cps))
	}
	// Should be turns 5 and 4.
	if cps[0].Turn != 5 || cps[1].Turn != 4 {
		t.Errorf("expected turns 5,4 got %d,%d", cps[0].Turn, cps[1].Turn)
	}
}

func TestPruneSidecar(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "prune-sidecar")

	for i := 0; i < 5; i++ {
		writeFile(t, dir, "f.txt", "v"+string(rune('A'+i)))
		if _, err := m.Capture(); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.Prune(2); err != nil {
		t.Fatal(err)
	}

	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 2 {
		t.Fatalf("expected 2, got %d", len(cps))
	}
	if cps[0].Turn != 5 || cps[1].Turn != 4 {
		t.Errorf("expected 5,4 got %d,%d", cps[0].Turn, cps[1].Turn)
	}
}

func TestPruneAt100(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "retention-100")

	// Create 105 checkpoints.
	for i := 0; i < 105; i++ {
		writeFile(t, dir, "f.txt", "v"+itoa(i))
		if _, err := m.Capture(); err != nil {
			t.Fatal(err)
		}
	}

	// Prune to default retention (100).
	if err := m.Prune(MaxRetention); err != nil {
		t.Fatal(err)
	}

	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 100 {
		t.Errorf("expected 100 checkpoints after prune, got %d", len(cps))
	}
	// Newest 100 should remain (turns 6–105).
	if cps[0].Turn != 105 || cps[99].Turn != 6 {
		t.Errorf("expected turns 105..6, got %d..%d", cps[0].Turn, cps[99].Turn)
	}
}

// ---- Edge cases ----

func TestRestoreNonexistentTurn(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "edge")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(99); err == nil {
		t.Error("expected error restoring nonexistent turn")
	}
}

func TestListEmpty(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "empty")
	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 0 {
		t.Errorf("expected 0 checkpoints, got %d", len(cps))
	}
}

func TestDefaultSessionName(t *testing.T) {
	m := NewManager(t.TempDir(), "")
	if m.SessionID != "default" {
		t.Errorf("expected default session name, got %q", m.SessionID)
	}
}

func TestItoa(t *testing.T) {
	cases := []struct{ in, out int }{
		{0, 0}, {1, 1}, {9, 9}, {10, 10}, {42, 42}, {100, 100},
	}
	for _, c := range cases {
		if got := parseTurnFromDir("turn-" + itoa(c.in)); got != c.out {
			t.Errorf("itoa/parse round-trip: in=%d got=%d", c.in, got)
		}
	}
}

func TestSidecarTimestamp(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "ts-test")
	writeFile(t, dir, "a.txt", "x\n")
	before := time.Now().Add(-time.Second)
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().Add(time.Second)
	if cp.Timestamp.Before(before) || cp.Timestamp.After(after) {
		t.Errorf("timestamp %v not in expected range [%v, %v]", cp.Timestamp, before, after)
	}
}

// Ensure runtime.GOOS is used for any platform-specific test logic.
var _ = runtime.GOOS
