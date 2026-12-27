package plans

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := configDirFunc
	configDirFunc = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDirFunc = old })
	return filepath.Join(dir, "lt", "plans")
}

func at(t *testing.T, s string) {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	old := nowFunc
	nowFunc = func() time.Time { return ts }
	t.Cleanup(func() { nowFunc = old })
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := useTempDir(t)
	at(t, "2026-12-27T10:11:12Z")
	p, err := Save(Plan{Task: "Fix: the \"login\" page!\nsecond line", CWD: `C:\work\app`, Model: "m1", Body: "# Plan\n\n---\n1. do it\n"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "20261227-101112-fix-the-login-page" {
		t.Errorf("name = %q", p.Name)
	}
	if _, err := os.Stat(filepath.Join(dir, p.Name+".md")); err != nil {
		t.Error(err)
	}
	got, err := Load(p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got.Task != p.Task || got.CWD != p.CWD || got.Model != "m1" || got.Body != "# Plan\n\n---\n1. do it\n" || !got.Created.Equal(p.Created) || got.Name != p.Name {
		t.Errorf("got %+v\nwant %+v", got, p)
	}
}

func TestSaveNeverOverwritesAndBoundsNames(t *testing.T) {
	useTempDir(t)
	at(t, "2026-12-27T10:11:12Z")
	a, err := Save(Plan{Task: "same", Body: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Save(Plan{Task: "same", Body: "b"})
	if err != nil || a.Name == b.Name {
		t.Fatalf("names %q and %q, err %v", a.Name, b.Name, err)
	}
	if got, _ := Load(a.Name); got.Body != "a" {
		t.Error("the first plan was overwritten")
	}
	long, err := Save(Plan{Task: strings.Repeat("word ", 100), Body: "x"})
	if err != nil || len(long.Name) > 70 {
		t.Errorf("name of %d bytes, err %v", len(long.Name), err)
	}
	if odd, err := Save(Plan{Task: "???", Body: "x"}); err != nil || odd.Name != "20261227-101112-plan" {
		t.Errorf("name = %q, err %v", odd.Name, err)
	}
	if _, err := Save(Plan{Task: "t", Body: " \n"}); err == nil {
		t.Error("an empty plan must be refused")
	}
}

func TestListNewestFirstAndLast(t *testing.T) {
	dir := useTempDir(t)
	if l, err := List(); err != nil || len(l) != 0 {
		t.Errorf("no folder: %v, %v", l, err)
	}
	if _, err := Load("last"); err == nil {
		t.Error("last with no plans must fail")
	}
	for _, s := range []string{"2026-12-01T00:00:00Z", "2026-12-03T00:00:00Z", "2026-12-02T00:00:00Z"} {
		at(t, s)
		if _, err := Save(Plan{Task: s, Body: s}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.md"), []byte("no header"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := List()
	if err != nil || len(l) != 3 || l[0].Task != "2026-12-03T00:00:00Z" || l[2].Task != "2026-12-01T00:00:00Z" {
		t.Errorf("list = %+v, err %v", l, err)
	}
	if last, err := Load("last"); err != nil || last.Task != "2026-12-03T00:00:00Z" {
		t.Errorf("last = %+v, err %v", last, err)
	}
}

func TestLoadRefusesPaths(t *testing.T) {
	useTempDir(t)
	for _, name := range []string{"", "../x", `..\x`, "a/b", "/etc/passwd", `C:\x`, "nope"} {
		if _, err := Load(name); err == nil {
			t.Errorf("Load(%q) succeeded", name)
		}
	}
}
