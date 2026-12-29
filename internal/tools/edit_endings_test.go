package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func editArgs(t *testing.T, old, new string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]string{"path": "f.txt", "old": old, "new": new})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEditMatchesWhateverTheLineEndings(t *testing.T) {
	for name, c := range map[string]struct{ file, old, new, want string }{
		"LF text in a CRLF file":     {"a\r\nb\r\nc\r\n", "a\nb\n", "a\nx\ny\n", "a\r\nx\r\ny\r\nc\r\n"},
		"CRLF text in an LF file":    {"a\nb\nc\n", "a\r\nb", "a\r\nx", "a\nx\nc\n"},
		"CRLF text in a CRLF file":   {"a\r\nb\r\n", "a\r\nb", "x\r\ny", "x\r\ny\r\n"},
		"one line becomes two":       {"a\r\nb\r\n", "b", "b\nc", "a\r\nb\r\nc\r\n"},
		"a line is removed":          {"a\r\nb\r\nc\r\n", "a\nb\n", "a\n", "a\r\nc\r\n"},
		"text starting with a break": {"a\r\nb\r\n", "\nb", "\nx", "a\r\nx\r\n"},
		"text ending with a break":   {"a\r\nb", "a\n", "z\n", "z\r\nb"},
		"other endings are kept":     {"a\nb\r\nc\r\nd\n", "a\nb\nc\nd\n", "a\nb\nX\nd\n", "a\nb\r\nX\r\nd\n"},
		"new lines in a mixed file":  {"a\nb\r\nc\n", "c", "c\nd", "a\nb\r\nc\nd\n"},
		"not only ASCII":             {"é\r\nü\r\n", "é\nü", "é\nö", "é\r\nö\r\n"},
		"a lone CR is not an ending": {"a\rb\r\nc\r\n", "b\nc", "b\nd", "a\rb\r\nd\r\n"},
		"no line break in the file":  {"ab", "b", "b\nc", "ab\nc"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(path, []byte(c.file), 0o600); err != nil {
				t.Fatal(err)
			}
			tool := &editFileTool{ws: &Workspace{Root: dir}}
			// The review shows the plan, so it must be what gets written.
			plan, err := tool.Plan(editArgs(t, c.old, c.new))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Old != c.file || plan.New != c.want {
				t.Errorf("plan %q -> %q, want %q -> %q", plan.Old, plan.New, c.file, c.want)
			}
			if _, err := tool.Execute(context.Background(), editArgs(t, c.old, c.new)); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(path); string(got) != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
		})
	}
}

func TestEditStaysUniqueAcrossLineEndings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	const file = "a\r\nb\r\n--\na\nb\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &editFileTool{ws: &Workspace{Root: dir}}
	for old, want := range map[string]string{"a\nb\n": "matches 2 times", "a\r\nb\r\n": "matches 2 times", "zzz": "not found"} {
		if _, err := tool.Execute(context.Background(), editArgs(t, old, "x")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", old, err, want)
		}
	}
	if _, err := tool.Execute(context.Background(), editArgs(t, "--\n", "--\r\n")); err == nil || !strings.Contains(err.Error(), "line endings") {
		t.Errorf("an edit of the line endings alone: err = %v, want it refused instead of silently doing nothing", err)
	}
	if got, _ := os.ReadFile(path); string(got) != file {
		t.Errorf("file = %q", got)
	}
}

func TestEditDescriptionSaysUnique(t *testing.T) {
	tool := &editFileTool{}
	text := tool.Description() + string(tool.Parameters())
	if strings.Contains(text, "first occurrence") || !strings.Contains(text, "exactly once") {
		t.Errorf("the model is told: %s", text)
	}
}
