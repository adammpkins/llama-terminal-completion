package checkpoint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain keeps sidecar checkpoints of test runs out of the user's config
// folder.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "lt-checkpoint-test-*")
	if err != nil {
		panic(err)
	}
	userConfigDirFunc = func() (string, error) { return dir, nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func mustSidecarRoot(t *testing.T, root, session string) string {
	t.Helper()
	dir, err := sidecarRoot(root, session)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A project from elsewhere may bring its own .lt folder.
func TestCheckpointsInTheProjectAreIgnored(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "proj")
	planted := filepath.Join(dir, ".lt", "checkpoints", "s")
	if err := writeJSON2(t, filepath.Join(planted, "turn-1", "manifest.json"), Manifest{SessionID: "s", Turn: 1, Timestamp: time.Now().Add(time.Hour), Files: []ManifestFile{{Path: "../victim"}}}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(planted, "victim"), "evil")
	m := NewManager(dir, "s")
	if cps, err := m.List(); err != nil || len(cps) != 0 {
		t.Errorf("listed %v, %v", cps, err)
	}
	if err := m.Restore(1); err == nil {
		t.Error("restored a planted checkpoint")
	}
	if _, err := os.Stat(filepath.Join(base, "victim")); err == nil {
		t.Error("a file outside the project was written")
	}
}

func writeJSON2(t *testing.T, path string, v any) error {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeJSON(path, v)
}

func TestRestoreStaysInTheProject(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "proj")
	write(t, filepath.Join(dir, "sub", "a.txt"), "one")
	m := NewManager(dir, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	write(t, filepath.Join(outside, "a.txt"), "mine")
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := m.Restore(cp.Turn); err == nil {
		t.Error("restored through a link that leaves the project")
	}
	if got := read(t, filepath.Join(outside, "a.txt")); got != "mine" {
		t.Errorf("the file outside now holds %q", got)
	}
}

// Working in the home folder puts the store inside the root.
func TestTheStoreIsNeitherCapturedNorCleaned(t *testing.T) {
	home := t.TempDir()
	old := userConfigDirFunc
	userConfigDirFunc = func() (string, error) { return filepath.Join(home, ".config"), nil }
	t.Cleanup(func() { userConfigDirFunc = old })
	write(t, filepath.Join(home, "a.txt"), "one")
	m := NewManager(home, "s")
	first, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "a.txt"), "two")
	if err := m.Restore(first.Turn); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(home, "a.txt")); got != "one" {
		t.Errorf("a.txt = %q", got)
	}
	if cps, err := m.List(); err != nil || len(cps) != 2 {
		t.Errorf("%d checkpoints left, %v; want 2", len(cps), err)
	}
	var manifest Manifest
	if err := readJSON(filepath.Join(mustSidecarRoot(t, home, "s"), "turn-2", "manifest.json"), &manifest); err != nil || len(manifest.Files) != 1 {
		t.Errorf("captured %v, %v; want only a.txt", manifest.Files, err)
	}
}

// The configuration of an unpacked repository can name programs. None may run,
// and the checkpoint must still be good.
func TestGitCheckpointsRunNoProgramsOfTheRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir, trace := t.TempDir(), filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	gitIn(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "one")
	write(t, filepath.Join(dir, "b.txt"), "bee")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "config", "core.fsmonitor", "echo fsmonitor >> '"+trace+"'; false")
	gitIn(t, dir, "config", "filter.x.clean", "echo clean >> '"+trace+"'; cat")
	gitIn(t, dir, "config", "filter.x.smudge", "echo smudge >> '"+trace+"'; cat")
	gitIn(t, dir, "config", "filter.x.required", "true")
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt filter=x\n")
	for _, hook := range []string{"post-index-change", "reference-transaction"} {
		path := filepath.Join(dir, ".git", "hooks", hook)
		write(t, path, "#!/bin/sh\necho "+hook+" >> '"+trace+"'\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	m := NewManager(dir, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if cp.Backend != BackendGit {
		t.Errorf("backend = %s", cp.Backend)
	}
	write(t, filepath.Join(dir, "a.txt"), "two")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(cp.Turn); err != nil {
		t.Fatal(err)
	}
	if a, b := read(t, filepath.Join(dir, "a.txt")), read(t, filepath.Join(dir, "b.txt")); a != "one" || b != "bee" {
		t.Errorf("restored %q and %q", a, b)
	}
	if ran, err := os.ReadFile(trace); err == nil {
		t.Errorf("programs of the repository ran:\n%s", ran)
	}
}

// git add looks into submodules with a second git, which has a configuration
// of its own.
func TestGitCheckpointsRunNoProgramsOfASubmodule(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir, trace := t.TempDir(), filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	sub := filepath.Join(dir, "sub [1]")
	commit := []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "x"}
	gitIn(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "one")
	write(t, filepath.Join(sub, "x.txt"), "x")
	write(t, filepath.Join(sub, ".gitattributes"), "*.txt filter=x\n")
	gitIn(t, sub, "init", "-q")
	gitIn(t, sub, "add", "-A")
	gitIn(t, sub, commit...)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, commit...)
	gitIn(t, sub, "config", "core.fsmonitor", "echo fsmonitor >> '"+trace+"'; false")
	gitIn(t, sub, "config", "filter.x.clean", "echo clean >> '"+trace+"'; cat")
	// Another time and the same size: git has to read the file to compare it.
	touch := func() {
		t.Helper()
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(sub, "x.txt"), old, old); err != nil {
			t.Fatal(err)
		}
	}

	touch()
	m := NewManager(dir, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "a.txt"), "two")
	touch()
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	if a, x := read(t, filepath.Join(dir, "a.txt")), read(t, filepath.Join(sub, "x.txt")); a != "one" || x != "x" {
		t.Errorf("restored %q and %q", a, x)
	}
	if ran, err := os.ReadFile(trace); err == nil {
		t.Errorf("programs of the submodule ran:\n%s", ran)
	}
	touch()
	gitIn(t, sub, "status", "--porcelain")
	if _, err := os.Stat(trace); err != nil {
		t.Error("the trap does not work, so this test proves nothing")
	}
}

// core.worktree can make git treat any folder as the project.
func TestAForeignWorkTreeIsNotUsed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	dir := filepath.Join(home, "proj")
	write(t, filepath.Join(home, "private.txt"), "mine")
	write(t, filepath.Join(dir, "a.txt"), "one")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "core.worktree", filepath.ToSlash(home))
	cp, err := NewManager(dir, "s").Capture()
	if err != nil {
		t.Fatal(err)
	}
	if cp.Backend != BackendSidecar {
		t.Errorf("backend = %s, want the sidecar", cp.Backend)
	}
}

func TestSubfoldersAndWorktreesStillUseGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "proj")
	write(t, filepath.Join(dir, "sub", "a.txt"), "one")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x")
	gitIn(t, dir, "worktree", "add", "-q", filepath.Join(base, "wt"))
	for _, d := range []string{dir, filepath.Join(dir, "sub"), filepath.Join(base, "wt")} {
		if !NewManager(d, "s").isGitRepo() {
			t.Errorf("%s does not count as a repository", strings.TrimPrefix(d, base))
		}
	}
}
