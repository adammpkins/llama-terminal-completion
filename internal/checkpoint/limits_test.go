package checkpoint

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// limitedManager is a manager for a folder outside git, with its store and
// its home folder in temporary places.
func limitedManager(t *testing.T) (*Manager, string) {
	t.Helper()
	store, home, root := t.TempDir(), t.TempDir(), t.TempDir()
	oldConfig, oldHome, oldGit := userConfigDirFunc, userHomeDirFunc, execGitFunc
	userConfigDirFunc = func() (string, error) { return store, nil }
	userHomeDirFunc = func() (string, error) { return home, nil }
	execGitFunc = func(string, ...string) (string, error) { return "", errors.New("not a repository") }
	t.Cleanup(func() { userConfigDirFunc, userHomeDirFunc, execGitFunc = oldConfig, oldHome, oldGit })
	return NewManager(root, "s"), home
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// storedFiles counts what lies in the store.
func storedFiles(t *testing.T) int {
	t.Helper()
	store, err := sidecarStore()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	_ = filepath.WalkDir(store, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func TestCaptureRefusesTooManyFiles(t *testing.T) {
	m, _ := limitedManager(t)
	m.MaxFiles = 3
	for _, n := range []string{"a", "b", "c", "d"} {
		putFile(t, filepath.Join(m.Root, n), n)
	}
	if _, err := m.Capture(); !errors.Is(err, ErrTooBig) {
		t.Fatalf("err = %v, want ErrTooBig", err)
	}
	if n := storedFiles(t); n != 0 {
		t.Errorf("%d files were copied before the limit was noticed", n)
	}
	m.MaxFiles = 4
	if _, err := m.Capture(); err != nil {
		t.Errorf("a folder at the limit: %v", err)
	}
}

func TestCaptureRefusesTooManyBytes(t *testing.T) {
	m, _ := limitedManager(t)
	m.MaxBytes = 10
	putFile(t, filepath.Join(m.Root, "a"), "123456")
	putFile(t, filepath.Join(m.Root, "b"), "123456")
	if _, err := m.Capture(); !errors.Is(err, ErrTooBig) {
		t.Fatalf("err = %v, want ErrTooBig", err)
	}
	if n := storedFiles(t); n != 0 {
		t.Errorf("%d files were copied before the limit was noticed", n)
	}
	// Ignored folders do not count.
	putFile(t, filepath.Join(m.Root, "node_modules", "x"), strings.Repeat("x", 50))
	m.MaxBytes = 12
	if _, err := m.Capture(); err != nil {
		t.Errorf("a folder at the limit: %v", err)
	}
}

func TestNoLimitCapturesAnything(t *testing.T) {
	m, home := limitedManager(t)
	m.Root, m.NoLimit, m.MaxFiles = home, true, 1
	putFile(t, filepath.Join(home, "a"), "a")
	putFile(t, filepath.Join(home, "b"), "b")
	if _, err := m.Capture(); err != nil {
		t.Errorf("NoLimit: %v", err)
	}
}

func TestDefaultLimits(t *testing.T) {
	if DefaultMaxFiles != 5000 || DefaultMaxBytes != 100<<20 {
		t.Errorf("defaults = %d files, %d bytes", DefaultMaxFiles, DefaultMaxBytes)
	}
}

// The home folder, everything above it and the root of a drive are never a
// project.
func TestCaptureRefusesHomeAndAbove(t *testing.T) {
	m, home := limitedManager(t)
	roots := []string{home, home + string(filepath.Separator), filepath.Dir(home), filepath.VolumeName(home) + string(filepath.Separator)}
	for _, root := range roots {
		m.Root = root
		if _, err := m.Capture(); !errors.Is(err, ErrHome) {
			t.Errorf("Capture in %s: %v, want ErrHome", root, err)
		}
	}
	if n := storedFiles(t); n != 0 {
		t.Errorf("%d files were copied", n)
	}
	m.Root = filepath.Join(home, "project")
	putFile(t, filepath.Join(m.Root, "a"), "a")
	if _, err := m.Capture(); err != nil {
		t.Errorf("a project below the home folder: %v", err)
	}
}

// "." is the current folder, also when that is the home folder.
func TestCaptureRefusesHomeAsDot(t *testing.T) {
	m, home := limitedManager(t)
	t.Chdir(home)
	for _, root := range []string{"", "."} {
		m.Root = root
		if _, err := m.Capture(); !errors.Is(err, ErrHome) {
			t.Errorf("Capture with root %q: %v, want ErrHome", root, err)
		}
	}
}

// A capture that fails, or that was cut off earlier, leaves nothing behind.
func TestCaptureLeavesNoHalfCopies(t *testing.T) {
	m, _ := limitedManager(t)
	putFile(t, filepath.Join(m.Root, "a"), "a")
	dir, err := checkpointDir(m.Root, m.SessionID, 1)
	if err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "files", "stale") // no manifest: cut off
	putFile(t, stale, "old")
	if _, err := m.Capture(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the rest of a cut-off capture is still there (%v)", err)
	}

	before := storedFiles(t)
	old := writeFileFunc
	writeFileFunc = func(name string, data []byte, mode os.FileMode) error {
		if filepath.Base(name) == "manifest.json" {
			return errors.New("disk full")
		}
		return old(name, data, mode)
	}
	defer func() { writeFileFunc = old }()
	if _, err := m.Capture(); err == nil {
		t.Fatal("the capture should fail")
	}
	if n := storedFiles(t); n != before {
		t.Errorf("the store has %d files, %d before the failed capture", n, before)
	}
}

// Prune also keeps the copies of a session within a total size. The newest
// checkpoint always stays.
func TestPruneKeepsTotalSize(t *testing.T) {
	m, _ := limitedManager(t)
	putFile(t, filepath.Join(m.Root, "a"), "1234567890")
	for range 4 {
		if _, err := m.Capture(); err != nil {
			t.Fatal(err)
		}
	}
	m.MaxTotalBytes = 25
	if err := m.Prune(100); err != nil {
		t.Fatal(err)
	}
	cps, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	turns := map[int]bool{}
	for _, c := range cps {
		turns[c.Turn] = true
	}
	if len(cps) != 2 || !turns[4] || !turns[3] {
		t.Errorf("kept %v, want turns 3 and 4", turns)
	}
	m.MaxTotalBytes = 1
	if err := m.Prune(100); err != nil {
		t.Fatal(err)
	}
	if cps, _ = m.List(); len(cps) != 1 || cps[0].Turn != 4 {
		t.Errorf("kept %v, want only the newest", cps)
	}
	if DefaultMaxTotalBytes != 1<<30 {
		t.Errorf("DefaultMaxTotalBytes = %d", DefaultMaxTotalBytes)
	}
}
