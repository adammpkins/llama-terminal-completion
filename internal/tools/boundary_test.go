package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFileToolsDoNotFollowLinksOut(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "proj"), filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(root, "real"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"out": outside, "file": secret, "in": filepath.Join(root, "real"), "dangling": filepath.Join(outside, "new"),
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	r := DefaultRegistry(&Workspace{Root: root}, nil)
	call := func(tool, path string) error {
		args, _ := json.Marshal(map[string]string{"path": path, "content": "evil", "old": "mine", "new": "evil", "pattern": "mine"})
		tl, _ := r.Get(tool)
		_, err := tl.Execute(context.Background(), args)
		return err
	}
	for _, c := range [][2]string{
		{"write_file", "out/x"}, {"write_file", "file"}, {"write_file", "dangling"}, {"edit_file", "file"}, {"edit_file", "out/secret"},
		{"read_file", "file"}, {"read_file", "out/secret"}, {"list_dir", "out"}, {"grep", "out"}, {"glob", "out"},
	} {
		if call(c[0], c[1]) == nil {
			t.Errorf("%s %s was allowed", c[0], c[1])
		}
	}
	if err := call("write_file", "in/x"); err != nil {
		t.Errorf("a link that stays inside: %v", err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "mine" {
		t.Errorf("the file outside holds %q", b)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("files appeared outside: %v", entries)
	}
}

func TestFileToolsLeaveGitAlone(t *testing.T) {
	root := t.TempDir()
	ws := &Workspace{Root: root}
	for _, p := range []string{".git/config", ".GIT/config", "sub/.git/config", ".git", ".git./config", ".git /config", "git~1/config", "GIT~2/hooks/x", ".git::$INDEX_ALLOCATION/config", "a/../.git/config"} {
		if _, err := ws.resolveWrite(p); err == nil {
			t.Errorf("writing %q was allowed", p)
		}
	}
	for _, p := range []string{".gitignore", ".gitattributes", ".github/workflows/x.yml", "git/config", "docs/git~notes.md"} {
		if _, err := ws.resolveWrite(p); err != nil {
			t.Errorf("writing %q: %v", p, err)
		}
	}
	if _, err := ws.resolve(".git/config"); err != nil {
		t.Errorf("reading .git: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, ".git"), filepath.Join(root, "g")); err == nil {
		_ = os.Mkdir(filepath.Join(root, ".git"), 0o755)
		if _, err := ws.resolveWrite("g/config"); err == nil {
			t.Error("writing to .git through a link was allowed")
		}
	}
}
