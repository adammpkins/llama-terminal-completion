package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newWS(t *testing.T) *Workspace {
	t.Helper()
	return &Workspace{Root: t.TempDir(), Shell: "/bin/sh"}
}

func TestReadFileTool(t *testing.T) {
	ws := newWS(t)
	if err := os.WriteFile(filepath.Join(ws.Root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := &readFileTool{ws: ws}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "hello" {
		t.Errorf("got %q, want hello", out)
	}
}

func TestWorkspaceBoundary(t *testing.T) {
	ws := newWS(t)
	tool := &readFileTool{ws: ws}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"../../etc/passwd"}`)); err == nil {
		t.Error("expected boundary error for path escaping workspace")
	}

	ws.AllowOutside = true
	// Now it should attempt the read (and fail only because the file may not
	// exist) rather than be rejected by the boundary.
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"/nonexistent-xyz"}`))
	if err != nil && strings.Contains(err.Error(), "outside the workspace") {
		t.Error("AllowOutside should bypass the boundary check")
	}
}

func TestWriteAndEditFileTool(t *testing.T) {
	ws := newWS(t)
	w := &writeFileTool{ws: ws}
	if _, err := w.Execute(context.Background(), json.RawMessage(`{"path":"sub/b.txt","content":"one two"}`)); err != nil {
		t.Fatalf("write error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(ws.Root, "sub", "b.txt"))
	if err != nil || string(data) != "one two" {
		t.Fatalf("file not written correctly: %q err=%v", data, err)
	}

	e := &editFileTool{ws: ws}
	if _, err := e.Execute(context.Background(), json.RawMessage(`{"path":"sub/b.txt","old":"two","new":"three"}`)); err != nil {
		t.Fatalf("edit error: %v", err)
	}
	data, _ = os.ReadFile(filepath.Join(ws.Root, "sub", "b.txt"))
	if string(data) != "one three" {
		t.Errorf("edit result %q, want 'one three'", data)
	}

	// Editing a non-existent 'old' should error.
	if _, err := e.Execute(context.Background(), json.RawMessage(`{"path":"sub/b.txt","old":"zzz","new":"x"}`)); err == nil {
		t.Error("expected error when 'old' text not found")
	}

	// Ambiguous (non-unique) 'old' should error rather than edit the wrong spot.
	if _, err := w.Execute(context.Background(), json.RawMessage(`{"path":"dup.txt","content":"x x x"}`)); err != nil {
		t.Fatalf("write dup error: %v", err)
	}
	if _, err := e.Execute(context.Background(), json.RawMessage(`{"path":"dup.txt","old":"x","new":"y"}`)); err == nil {
		t.Error("expected error for ambiguous (multiple) match")
	}
}

func TestRunCommandTool(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Skipping shell test on Windows")
	}
	ws := newWS(t)
	tool := &runCommandTool{ws: ws}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"echo hi"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "hi") {
		t.Errorf("got %q, want output containing hi", out)
	}
}

func TestWebFetchToolUsesInjectedFetcher(t *testing.T) {
	ws := newWS(t)
	called := false
	tool := &webFetchTool{ws: ws, fetch: func(ctx context.Context, url string) (string, error) {
		called = true
		return "fetched:" + url, nil
	}}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"http://example.com"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called || out != "fetched:http://example.com" {
		t.Errorf("injected fetcher not used; got %q", out)
	}
}

func TestRegistryDefinitionsAndFilter(t *testing.T) {
	ws := newWS(t)
	r := DefaultRegistry(ws, nil)
	want := []string{"read_file", "list_dir", "grep", "glob", "todo_write", "write_file", "edit_file", "run_command", "web_fetch", "web_search"}
	if len(r.List()) != len(want) {
		t.Fatalf("expected %d built-in tools, got %d", len(want), len(r.List()))
	}
	for i, name := range want {
		if r.List()[i].Name() != name {
			t.Errorf("tool %d: got %q, want %q", i, r.List()[i].Name(), name)
		}
	}
	defs := r.Definitions()
	if len(defs) != len(r.List()) || len(defs) == 0 {
		t.Fatalf("definitions count mismatch: %d vs %d", len(defs), len(r.List()))
	}
	for _, d := range defs {
		if d.Type != "function" || d.Function.Name == "" {
			t.Errorf("bad definition: %+v", d)
		}
	}

	sub := r.Filter([]string{"read_file", "nope"})
	if len(sub.List()) != 1 {
		t.Errorf("filter expected 1 tool, got %d", len(sub.List()))
	}
	if _, ok := sub.Get("read_file"); !ok {
		t.Error("filtered registry missing read_file")
	}
}

func TestTruncate(t *testing.T) {
	ws := &Workspace{Root: ".", MaxOutput: 5}
	out := ws.truncate("abcdefghij")
	if !strings.HasPrefix(out, "abcde") || !strings.Contains(out, "truncated") {
		t.Errorf("unexpected truncation: %q", out)
	}
}

// writeTree creates files (slash-separated names) under root for search tests.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGrepTool(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		args    string
		want    string
		wantErr string
	}{
		{
			name:  "basic match",
			files: map[string]string{"a.txt": "hello world\nfoo bar\nhello again\n"},
			args:  `{"pattern":"hello"}`,
			want:  "a.txt:1: hello world\na.txt:3: hello again",
		},
		{
			name:  "no match",
			files: map[string]string{"a.txt": "abc\n"},
			args:  `{"pattern":"zzz"}`,
			want:  "(no matches)",
		},
		{
			name:  "sorted across files",
			files: map[string]string{"b/x.txt": "match here\n", "a/y.txt": "match here\n"},
			args:  `{"pattern":"match"}`,
			want:  "a/y.txt:1: match here\nb/x.txt:1: match here",
		},
		{
			name:  "include filter",
			files: map[string]string{"a.go": "needle\n", "a.txt": "needle\n"},
			args:  `{"pattern":"needle","include":"*.go"}`,
			want:  "a.go:1: needle",
		},
		{
			name:  "case sensitive by default",
			files: map[string]string{"a.txt": "Hello\n"},
			args:  `{"pattern":"hello"}`,
			want:  "(no matches)",
		},
		{
			name:  "case insensitive opt-in",
			files: map[string]string{"a.txt": "Hello\n"},
			args:  `{"pattern":"hello","case_sensitive":false}`,
			want:  "a.txt:1: Hello",
		},
		{
			name:  "max results truncation",
			files: map[string]string{"a.txt": "x\nx\nx\nx\nx\n"},
			args:  `{"pattern":"x","max_results":2}`,
			want:  "a.txt:1: x\na.txt:2: x\n... truncated at 2 matches",
		},
		{
			name:    "invalid regex",
			files:   map[string]string{"a.txt": "abc\n"},
			args:    `{"pattern":"("}`,
			wantErr: "invalid pattern",
		},
		{
			name:    "boundary escape",
			files:   map[string]string{"a.txt": "abc\n"},
			args:    `{"pattern":"abc","path":"../../outside"}`,
			wantErr: "outside the workspace",
		},
		{
			name:  "binary file skipped",
			files: map[string]string{"data.bin": "secret\x00bytes\nsecret\n"},
			args:  `{"pattern":"secret"}`,
			want:  "(no matches)",
		},
		{
			name:  "junk dirs skipped",
			files: map[string]string{".git/config": "refurl\n", "node_modules/p.js": "refurl\n", "keep.txt": "refurl\n"},
			args:  `{"pattern":"refurl"}`,
			want:  "keep.txt:1: refurl",
		},
		{
			name:  "line text trimmed",
			files: map[string]string{"a.txt": "   spaced line  \n"},
			args:  `{"pattern":"spaced"}`,
			want:  "a.txt:1: spaced line",
		},
		{
			name:  "file as search root",
			files: map[string]string{"sub/a.txt": "needle\n"},
			args:  `{"pattern":"needle","path":"sub/a.txt"}`,
			want:  "a.txt:1: needle",
		},
		{
			name:    "missing pattern",
			files:   map[string]string{},
			args:    `{}`,
			wantErr: "pattern is required",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws := newWS(t)
			writeTree(t, ws.Root, tc.files)
			tool := &grepTool{ws: ws}
			out, err := tool.Execute(context.Background(), json.RawMessage(tc.args))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v (out %q)", tc.wantErr, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out != tc.want {
				t.Errorf("got %q, want %q", out, tc.want)
			}
		})
	}
}

func TestGlobTool(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		args    string
		want    string
		wantErr string
	}{
		{
			name:  "star in root",
			files: map[string]string{"a.go": "", "b.txt": ""},
			args:  `{"pattern":"*.go"}`,
			want:  "a.go",
		},
		{
			name:  "double star nested",
			files: map[string]string{"a.go": "", "deep/x/y.go": ""},
			args:  `{"pattern":"**/*.go"}`,
			want:  "a.go\ndeep/x/y.go",
		},
		{
			name:  "no match",
			files: map[string]string{"a.go": ""},
			args:  `{"pattern":"*.rs"}`,
			want:  "(no matches)",
		},
		{
			name:  "sorted output",
			files: map[string]string{"b.go": "", "A.go": ""},
			args:  `{"pattern":"*.go"}`,
			want:  "A.go\nb.go",
		},
		{
			name:  "case insensitive",
			files: map[string]string{"README.md": ""},
			args:  `{"pattern":"readme.md"}`,
			want:  "README.md",
		},
		{
			name:    "boundary escape",
			files:   map[string]string{"a.go": ""},
			args:    `{"pattern":"*.go","path":"../.."}`,
			wantErr: "outside the workspace",
		},
		{
			name:  "bare filename matches root only",
			files: map[string]string{"main.go": "", "sub/main.go": ""},
			args:  `{"pattern":"main.go"}`,
			want:  "main.go",
		},
		{
			name:  "single star does not cross segments",
			files: map[string]string{"a/b.go": ""},
			args:  `{"pattern":"*.go"}`,
			want:  "(no matches)",
		},
		{
			name:  "question mark",
			files: map[string]string{"a1.go": "", "ab.txt": ""},
			args:  `{"pattern":"a?.go"}`,
			want:  "a1.go",
		},
		{
			name:  "junk dirs skipped",
			files: map[string]string{".git/x.go": "", "node_modules/y.go": "", "keep.go": ""},
			args:  `{"pattern":"**/*.go"}`,
			want:  "keep.go",
		},
		{
			name:    "missing pattern",
			files:   map[string]string{},
			args:    `{}`,
			wantErr: "pattern is required",
		},
		{
			name:    "invalid pattern",
			files:   map[string]string{"a.go": ""},
			args:    `{"pattern":"["}`,
			wantErr: "invalid pattern",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws := newWS(t)
			writeTree(t, ws.Root, tc.files)
			tool := &globTool{ws: ws}
			out, err := tool.Execute(context.Background(), json.RawMessage(tc.args))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v (out %q)", tc.wantErr, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out != tc.want {
				t.Errorf("got %q, want %q", out, tc.want)
			}
		})
	}
}

func TestGlobToolTruncation(t *testing.T) {
	ws := newWS(t)
	for i := 0; i < 505; i++ {
		name := fmt.Sprintf("f%03d.go", i)
		if err := os.WriteFile(filepath.Join(ws.Root, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tool := &globTool{ws: ws}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"pattern":"*.go"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 501 {
		t.Fatalf("expected 501 lines (500 paths + note), got %d", len(lines))
	}
	if lines[0] != "f000.go" || lines[499] != "f499.go" {
		t.Errorf("unexpected first/last paths: %q ... %q", lines[0], lines[499])
	}
	if lines[500] != "... truncated at 500 files" {
		t.Errorf("unexpected truncation note: %q", lines[500])
	}
}

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		path string
		pat  string
		want bool
	}{
		{"a.go", "a.go", true},
		{"a.go", "*.go", true},
		{"a/b.go", "*.go", false},
		{"b.go", "**/*.go", true},
		{"a/b.go", "**/*.go", true},
		{"a/b/c.go", "**/*.go", true},
		{"a/b.go", "*/b.go", true},
		{"a/b/c.go", "*/b.go", false},
		{"a/b.go", "a/**/b.go", true},
		{"a/b.go", "a/**/c.go", false},
		{"a/b.go", "**", true},
		{"A.GO", "*.go", true},
		{"a/x/b.go", "a/*/b.go", true},
		{"a/b.go", "a/*/b.go", false},
	}
	for _, tc := range tests {
		if got := globMatch(tc.path, tc.pat); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.path, tc.pat, got, tc.want)
		}
	}
}
