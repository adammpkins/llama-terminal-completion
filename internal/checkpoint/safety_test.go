package checkpoint

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// git runs a git command in dir and returns its trimmed output.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// userState is everything about the user's repository that lt must not touch.
func userState(t *testing.T, dir string) string {
	t.Helper()
	return strings.Join([]string{
		"branch " + git(t, dir, "symbolic-ref", "HEAD"),
		"head " + git(t, dir, "rev-parse", "HEAD"),
		"heads " + git(t, dir, "for-each-ref", "refs/heads"),
		"index " + git(t, dir, "ls-files", "--stage"),
	}, "\n")
}

func committedRepo(t *testing.T) string {
	t.Helper()
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	git(t, root, "config", "core.autocrlf", "false")
	writeFile(t, root, "a.txt", "one\n")
	writeFile(t, root, "sub/b.txt", "bee\n")
	writeFile(t, root, ".gitignore", "secret.env\n")
	git(t, root, "add", ".")
	git(t, root, "commit", "-q", "-m", "one")
	writeFile(t, root, "a.txt", "two\n")
	git(t, root, "commit", "-q", "-am", "two")
	return root
}

func mustExist(t *testing.T, root, rel, want string) {
	t.Helper()
	if got := readAllFile(t, filepath.Join(root, rel)); got != want {
		t.Errorf("%s = %q, want %q", rel, got, want)
	}
}

func mustNotExist(t *testing.T, root, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, rel)); !os.IsNotExist(err) {
		t.Errorf("%s should not exist (err=%v)", rel, err)
	}
}

// Capturing and restoring must leave HEAD, every branch and the index alone,
// including a partly staged index.
func TestGitCaptureAndRestoreLeaveHistoryAndIndexAlone(t *testing.T) {
	root := committedRepo(t)
	writeFile(t, root, "a.txt", "staged\n")
	git(t, root, "add", "a.txt")
	writeFile(t, root, "a.txt", "dirty\n")
	writeFile(t, root, "untracked.txt", "mine\n")
	writeFile(t, root, "secret.env", "key\n")
	before := userState(t, root)

	m := NewManager(root, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if got := userState(t, root); got != before {
		t.Fatalf("Capture changed the user's repository:\n%s\n--- want ---\n%s", got, before)
	}

	writeFile(t, root, "a.txt", "agent\n")
	writeFile(t, root, "agent/new.txt", "agent\n")
	if err := os.Remove(filepath.Join(root, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "untracked.txt")); err != nil {
		t.Fatal(err)
	}

	if err := m.Restore(cp.Turn); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := userState(t, root); got != before {
		t.Errorf("Restore changed the user's repository:\n%s\n--- want ---\n%s", got, before)
	}
	mustExist(t, root, "a.txt", "dirty\n")
	mustExist(t, root, "sub/b.txt", "bee\n")
	mustExist(t, root, "untracked.txt", "mine\n")
	mustExist(t, root, "secret.env", "key\n")
	mustNotExist(t, root, "agent/new.txt")
}

// A restore must itself be undoable by capturing first and restoring that.
func TestGitRestoreRoundTrip(t *testing.T) {
	root := committedRepo(t)
	m := NewManager(root, "s")
	first, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.txt", "agent\n")
	writeFile(t, root, "new.txt", "agent\n")
	second, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(first.Turn); err != nil {
		t.Fatal(err)
	}
	mustExist(t, root, "a.txt", "two\n")
	mustNotExist(t, root, "new.txt")
	if err := m.Restore(second.Turn); err != nil {
		t.Fatal(err)
	}
	mustExist(t, root, "a.txt", "agent\n")
	mustExist(t, root, "new.txt", "agent\n")
}

// Running lt from a subdirectory covers the whole repository.
func TestGitCaptureAndRestoreFromSubdirectory(t *testing.T) {
	root := committedRepo(t)
	before := userState(t, root)
	m := NewManager(filepath.Join(root, "sub"), "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.txt", "agent\n")
	writeFile(t, root, "sub/b.txt", "agent\n")
	writeFile(t, root, "sub/new.txt", "agent\n")
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	mustExist(t, root, "a.txt", "two\n")
	mustExist(t, root, "sub/b.txt", "bee\n")
	mustNotExist(t, root, "sub/new.txt")
	if got := userState(t, root); got != before {
		t.Errorf("user state changed:\n%s", got)
	}
}

// A fresh repository has no commits, and the user may have no git identity.
func TestGitCaptureWithoutCommitsOrIdentity(t *testing.T) {
	if !gitAvailable(t) {
		t.Skip("git not available")
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "config", "user.useConfigOnly", "true")
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_SYSTEM", empty)
	writeFile(t, root, "a.txt", "one\n")

	m := NewManager(root, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	writeFile(t, root, "a.txt", "agent\n")
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	mustExist(t, root, "a.txt", "one\n")
	if out := git(t, root, "ls-files", "--stage"); out != "" {
		t.Errorf("index should stay empty, got %s", out)
	}
}

// No temporary index may be left behind in the repository.
func TestGitLeavesNoTemporaryFiles(t *testing.T) {
	root := committedRepo(t)
	list := func() string {
		entries, err := os.ReadDir(filepath.Join(root, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return strings.Join(names, " ")
	}
	before := list()
	m := NewManager(root, "s")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(1); err != nil {
		t.Fatal(err)
	}
	if after := list(); after != before {
		t.Errorf(".git entries changed: %q -> %q", before, after)
	}
}

// Files the sidecar could not capture (symlinks, unreadable files) were never
// saved, so a restore must not delete them.
func TestSidecarRestoreKeepsFilesItCouldNotCapture(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "one\n")
	writeFile(t, dir, "locked.txt", "precious\n")
	link := filepath.Join(dir, "link.txt")
	haveLink := os.Symlink(filepath.Join(dir, "a.txt"), link) == nil

	orig := readFileFunc
	readFileFunc = func(p string) ([]byte, error) {
		if filepath.Base(p) == "locked.txt" {
			return nil, os.ErrPermission
		}
		return orig(p)
	}
	m := NewManager(dir, "s")
	cp, err := m.Capture()
	readFileFunc = orig
	if err != nil {
		t.Fatalf("one unreadable file must not fail the capture: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(mustSidecarRoot(t, dir, "s"), cp.Ref, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(manifest.Skipped, " "), "locked.txt") {
		t.Errorf("manifest.Skipped = %v, want locked.txt", manifest.Skipped)
	}

	writeFile(t, dir, "a.txt", "agent\n")
	writeFile(t, dir, "new.txt", "agent\n")
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	mustExist(t, dir, "a.txt", "one\n")
	mustExist(t, dir, "locked.txt", "precious\n")
	mustNotExist(t, dir, "new.txt")
	if haveLink {
		if _, err := os.Lstat(link); err != nil {
			t.Errorf("restore deleted a symlink it never captured: %v", err)
		}
	}
}

func TestSidecarRestoreKeepsFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want 0755", info.Mode().Perm())
	}
}

// A read-only file must not abort a restore halfway, and stays read-only.
func TestSidecarRestoreHandlesReadOnlyFiles(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "a-locked.txt")
	other := filepath.Join(dir, "b.txt")
	for _, p := range []string{locked, other} {
		if err := os.WriteFile(p, []byte("before"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(locked, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })
	m := NewManager(dir, "s")
	cp, err := m.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(cp.Turn); err != nil {
		t.Fatal(err)
	}
	mustExist(t, dir, "a-locked.txt", "before")
	mustExist(t, dir, "b.txt", "before")
	info, err := os.Stat(locked)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Errorf("mode = %v, want read-only", info.Mode().Perm())
	}
}
