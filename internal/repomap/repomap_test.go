package repomap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func build(t *testing.T, root string, o Options) string {
	t.Helper()
	out, err := Build(context.Background(), root, o)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBuildListsDefinitionsPerLanguage(t *testing.T) {
	cases := map[string]struct {
		file, src string
		want      []string
	}{
		"go":         {"a.go", "package a\n\ntype Store struct{}\n\nfunc (s *Store) Save(x int) error { return nil }\n\nfunc Open() *Store { return nil }\n", []string{"type Store struct", "func (s *Store) Save(x int) error", "func Open() *Store"}},
		"python":     {"a.py", "class Store:\n    def save(self, x):\n        return x\n\ndef open_store():\n    return Store()\n", []string{"class Store", "def save(self, x)", "def open_store()"}},
		"javascript": {"a.js", "class Store {\n  save(x) { return x }\n}\nfunction openStore() { return new Store() }\n", []string{"class Store", "save(x)", "function openStore()"}},
		"typescript": {"a.ts", "interface Shape { x: number }\nclass Store {\n  save(x: number): void {}\n}\nfunction openStore(): Store { return new Store() }\n", []string{"interface Shape", "class Store", "save(x: number)", "function openStore()"}},
		"tsx":        {"a.tsx", "function App(): any { return <div/> }\n", []string{"function App()"}},
		"java":       {"A.java", "class Store {\n  int save(int x) { return x; }\n}\n", []string{"class Store", "int save(int x)"}},
		"rust":       {"a.rs", "struct Store;\nimpl Store {\n    fn save(&self) {}\n}\nfn open_store() -> Store { Store }\n", []string{"struct Store", "fn save(&self)", "fn open_store()"}},
		"c":          {"a.c", "struct store { int x; };\nint save(int x) { return x; }\n", []string{"struct store", "int save(int x)"}},
		"cpp":        {"a.cpp", "class Store {\n public:\n  int save(int x) { return x; }\n};\nint openStore() { return 1; }\n", []string{"class Store", "int openStore()"}},
		"php":        {"a.php", "<?php\nclass Store {\n  public function save($x) { return $x; }\n}\nfunction open_store() {}\n", []string{"class Store", "function save($x)", "function open_store()"}},
		"ruby":       {"a.rb", "class Store\n  def save(x)\n    x\n  end\nend\n", []string{"class Store", "def save(x)"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, map[string]string{tc.file: tc.src})
			out := build(t, root, Options{MaxTokens: 1000})
			if !strings.Contains(out, tc.file) {
				t.Errorf("no file name in:\n%s", out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in:\n%s", w, out)
				}
			}
		})
	}
}

// many writes n files nobody uses and one that every other file calls.
func many(t *testing.T, root string, n int) {
	files := map[string]string{"zz/core.go": "package zz\n\nfunc CoreEngine() {}\n"}
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("pkg/f%03d.go", i)] = fmt.Sprintf("package pkg\n\nfunc Leaf%03d() { zz.CoreEngine() }\n", i)
	}
	write(t, root, files)
}

func TestBuildRanksWhatOthersUseFirstAndKeepsTheBudget(t *testing.T) {
	root := t.TempDir()
	many(t, root, 200)
	out := build(t, root, Options{MaxTokens: 200})
	if !strings.Contains(out, "CoreEngine()") {
		t.Errorf("the most-used symbol is missing:\n%s", out)
	}
	if got := len(out) / 4; got > 200 {
		t.Errorf("map is about %d tokens, budget 200", got)
	}
	if again := build(t, root, Options{MaxTokens: 200}); again != out {
		t.Error("two builds differ")
	}
}

func TestBuildFocusMovesFilesUp(t *testing.T) {
	root := t.TempDir()
	many(t, root, 200)
	if out := build(t, root, Options{MaxTokens: 200}); strings.Contains(out, "Leaf177") {
		t.Fatal("test needs Leaf177 to miss the plain map")
	}
	for _, focus := range []string{"please fix pkg/f177.go", "what does Leaf177 do?", "look at f177.go"} {
		if out := build(t, root, Options{MaxTokens: 200, Focus: focus}); !strings.Contains(out, "Leaf177") {
			t.Errorf("focus %q did not bring Leaf177 in:\n%s", focus, out)
		}
	}
}

func TestBuildSkipsJunk(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"ok.go":               "package a\n\nfunc Good() {}\n",
		"node_modules/x/i.js": "function Dep() {}\n",
		"vendor/v/v.go":       "package v\n\nfunc Vendored() {}\n",
		".hidden/h.go":        "package h\n\nfunc Hidden() {}\n",
		"big.go":              "package a\n\nfunc Big() {}\n//" + strings.Repeat("x", 600*1024),
		"readme.md":           "# func NotCode()",
		"broken.go":           "package a\n\nfunc Half( {\n",
		"ignored/gen.go":      "package g\n\nfunc Generated() {}\n",
		"win.go":              "package a\r\n\r\nfunc Windows() {}\r\n",
	})
	out := build(t, root, Options{MaxTokens: 1000, Skip: func(rel string) bool { return strings.HasPrefix(rel, "ignored/") }})
	for _, no := range []string{"Dep", "Vendored", "Hidden", "Big", "NotCode", "Generated", "\r"} {
		if strings.Contains(out, no) {
			t.Errorf("map contains %q:\n%s", no, out)
		}
	}
	for _, yes := range []string{"func Good()", "func Windows()"} {
		if !strings.Contains(out, yes) {
			t.Errorf("map lacks %q:\n%s", yes, out)
		}
	}
}

func TestBuildEmptyCases(t *testing.T) {
	if out := build(t, t.TempDir(), Options{MaxTokens: 100}); out != "" {
		t.Errorf("an empty folder gave %q", out)
	}
	root := t.TempDir()
	many(t, root, 1)
	if out := build(t, root, Options{MaxTokens: 0}); out != "" {
		t.Errorf("no budget gave %q", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, root, Options{MaxTokens: 100}); err == nil {
		t.Error("a cancelled context must return an error")
	}
}

func TestMapperReusesUnchangedFiles(t *testing.T) {
	root := t.TempDir()
	many(t, root, 5)
	m := NewMapper(root)
	o := Options{MaxTokens: 1000}
	if _, err := m.Build(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if m.Parsed() != 6 {
		t.Errorf("parsed %d files, want 6", m.Parsed())
	}
	write(t, root, map[string]string{"pkg/f000.go": "package pkg\n\nfunc RenamedLeafFunction() {}\n"})
	out, err := m.Build(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if m.Parsed() != 7 || !strings.Contains(out, "RenamedLeafFunction") || strings.Contains(out, "Leaf000") {
		t.Errorf("parsed %d files in all, want 7 and the new name:\n%s", m.Parsed(), out)
	}
}
