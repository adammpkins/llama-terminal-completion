package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tryEdit(t *testing.T, file, old, new string) (got, out string, err error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &editFileTool{ws: &Workspace{Root: dir}}
	plan, planErr := tool.Plan(editArgs(t, old, new))
	out, err = tool.Execute(context.Background(), editArgs(t, old, new))
	if (planErr == nil) != (err == nil) {
		t.Errorf("plan: %v, execute: %v", planErr, err)
	}
	b, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	// What the user reviews is what gets written.
	if err == nil && plan.New != string(b) {
		t.Errorf("plan %q, written %q", plan.New, b)
	}
	return string(b), out, err
}

func TestEditForgivesWhitespace(t *testing.T) {
	for name, c := range map[string]struct{ file, old, new, want string }{
		"spaces at a line end in the file": {
			"a \nb\t\nc\n", "a\nb\n", "x\ny\n", "x\ny\nc\n"},
		"spaces at a line end in the search": {
			"a\nb\nc\n", "a  \nb\n", "x\nb\n", "x\nb\nc\n"},
		"a blank line with spaces": {
			"a\n  \nb\n", "a\n\nb", "a\n\nz", "a\n\nz\n"},
		"indentation left out": {
			"func f() {\n\tif x {\n\t\treturn 1\n\t}\n}\n", "if x {\n\treturn 1\n}", "if x {\n\treturn 2\n}",
			"func f() {\n\tif x {\n\t\treturn 2\n\t}\n}\n"},
		"too much indentation": {
			"def f():\n  return 1\n", "    def f():\n      return 1", "    def f():\n      return 2", "def f():\n  return 2\n"},
		"spaces for tabs": {
			"func f() {\n\tif x {\n\t\treturn 1\n\t}\n}\n", "    if x {\n        return 1\n    }",
			"    if x {\n        if y {\n            return 2\n        }\n    }",
			"func f() {\n\tif x {\n\t\tif y {\n\t\t\treturn 2\n\t\t}\n\t}\n}\n"},
		"tabs for spaces": {
			"if x:\n    a()\n    b()\n", "\ta()\n\tb()", "\ta()\n\tif y:\n\t\tb()", "if x:\n    a()\n    if y:\n        b()\n"},
		"Windows line endings stay": {
			"\ta\r\n\tb\r\nc\r\n", "a\nb", "a\nx\ny", "\ta\r\n\tx\r\n\ty\r\nc\r\n"},
		"no line break at the end": {
			"a\n\tb", "a\nb\n", "a\nc\n", ""}, // the shift differs between the lines: refused
		"only the inner lines are off": { // shifting all of them would move the first
			"if x:\n    a()\n", "if x:\n  a()", "if x:\n  b()", ""},
		"blank lines around both texts": {
			"a\n\tb\nc\n", "\nb\n\n", "\nx\n\n", "a\n\tx\nc\n"},
		"removing lines": {
			"a\n\tb \n\tc\nd\n", "b\nc\n", "", "a\nd\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, out, err := tryEdit(t, c.file, c.old, c.new)
			if c.want == "" {
				if err == nil || got != c.file {
					t.Errorf("file %q, err %v; want a refusal", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
			if !strings.Contains(out, "whitespace") {
				t.Errorf("the result does not mention it: %q", out)
			}
		})
	}
}

func TestEditStillRefusesWhenUnsure(t *testing.T) {
	for name, c := range map[string]struct{ file, old, new, says string }{
		"two places apart from whitespace":     {"\tx = 1\n\t\tx = 1\n", "    x = 1", "    x = 2", "2 times"},
		"two places, one with odd indentation": {"\tif x\n\t\ty\n--\n\tif x\n\t  y\n", "if x\n\ty", "z", "2 times"},
		"part of a line":                       {"\tfoo  bar\n", "foo bar", "x", "not found"},
		"a word differs":                       {"\treturn one\n", "return two", "x", "not found"},
		"only whitespace":                      {"a\n\nb\n", "  \n  ", "x", "not found"},
		"capitals differ":                      {"\tReturn\n", "return", "x", "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := tryEdit(t, c.file, c.old, c.new)
			if err == nil || !strings.Contains(err.Error(), c.says) || got != c.file {
				t.Errorf("file %q, err %v", got, err)
			}
		})
	}
}

func TestEditErrorShowsTheClosestLines(t *testing.T) {
	file := "package a\n\nfunc add(a, b int) int {\n\treturn a + b\n}\n\nfunc sub(a, b int) int {\n\treturn a - b\n}\n"
	_, _, err := tryEdit(t, file, "func sub(a, b int) int {\n\treturn b - a\n}", "x")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"not found", "closest", "7: func sub(a, b int) int {", "8: \treturn a - b", "9: }"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is missing in: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "func add") {
		t.Errorf("shows more than the closest lines: %v", err)
	}
	// Nothing alike: no misleading suggestion.
	if _, _, err := tryEdit(t, file, "SELECT * FROM users", "x"); err == nil || strings.Contains(err.Error(), "closest") {
		t.Errorf("err = %v", err)
	}
	// A long search text must not flood a small context window.
	long := strings.Repeat("some line of text\n", 400)
	if _, _, err := tryEdit(t, long+"end\n", long+"END\n", "x"); err == nil || len(err.Error()) > 2000 {
		t.Errorf("error of %d bytes", len(err.Error()))
	}
}

func TestEditSaysWhenItIsAlreadyDone(t *testing.T) {
	_, _, err := tryEdit(t, "a\nreturn 2 // fixed\nb\n", "return 1", "return 2 // fixed")
	if err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("err = %v", err)
	}
}
