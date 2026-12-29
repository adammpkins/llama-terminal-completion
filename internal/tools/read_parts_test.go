package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func readWith(t *testing.T, content, args string, limit int) (string, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &readFileTool{ws: &Workspace{Root: dir, MaxOutput: limit}}
	return tool.Execute(context.Background(), json.RawMessage(args))
}

func TestReadFileInParts(t *testing.T) {
	five := "l1\nl2\nl3\nl4\nl5\n"
	for name, c := range map[string]struct{ content, args, want string }{
		"a file that fits stays as it is": {five, `{"path":"f.txt"}`, five},
		"no line break at the end":        {"a\nb", `{"path":"f.txt"}`, "a\nb"},
		"an empty file":                   {"", `{"path":"f.txt"}`, "(empty file)"},
		"the middle":                      {five, `{"path":"f.txt","start_line":2,"max_lines":2}`, "l2\nl3\n[lines 2-3 of 5; continue with start_line 4]"},
		"up to the end":                   {five, `{"path":"f.txt","start_line":4}`, "l4\nl5\n[lines 4-5 of 5; end of file]"},
		"more lines than there are":       {five, `{"path":"f.txt","start_line":4,"max_lines":99}`, "l4\nl5\n[lines 4-5 of 5; end of file]"},
		"only a count":                    {five, `{"path":"f.txt","max_lines":1}`, "l1\n[lines 1-1 of 5; continue with start_line 2]"},
		"Windows line endings":            {"a\r\nb\r\nc\r\n", `{"path":"f.txt","start_line":2,"max_lines":1}`, "b\r\n[lines 2-2 of 3; continue with start_line 3]"},
		"the last line has no line break": {"a\nb", `{"path":"f.txt","start_line":2}`, "b\n[lines 2-2 of 2; end of file]"},
		"zero means not given":            {five, `{"path":"f.txt","start_line":0,"max_lines":0}`, five},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readWith(t, c.content, c.args, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
	if _, err := readWith(t, five, `{"path":"f.txt","start_line":6}`, 0); err == nil || !strings.Contains(err.Error(), "has 5 lines") {
		t.Errorf("start past the end: err = %v, want one that says the file has 5 lines", err)
	}
	for _, args := range []string{`{"path":"f.txt","start_line":-1}`, `{"path":"f.txt","max_lines":-1}`} {
		if _, err := readWith(t, five, args, 0); err == nil {
			t.Errorf("%s: no error", args)
		}
	}
}

// Following the hints must give the whole file, whatever its size.
func TestReadFileHintsLeadThroughTheWholeFile(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&b, "line %d é\n", i)
	}
	const limit = 1000
	var got strings.Builder
	args := `{"path":"f.txt"}`
	for n := 0; n < 100; n++ {
		out, err := readWith(t, b.String(), args, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > limit+200 {
			t.Fatalf("result of %d bytes, limit %d", len(out), limit)
		}
		at := strings.LastIndex(out, "[lines ")
		if at < 0 {
			t.Fatalf("no hint in %q", out)
		}
		got.WriteString(out[:at])
		var from, to, all, next int
		if _, err := fmt.Sscanf(out[at:], "[lines %d-%d of %d; continue with start_line %d]", &from, &to, &all, &next); err != nil {
			break
		}
		if next != to+1 {
			t.Fatalf("hint %q", out[at:])
		}
		args = fmt.Sprintf(`{"path":"f.txt","start_line":%d}`, next)
	}
	if got.String() != b.String() {
		t.Errorf("the parts do not add up to the file (%d of %d bytes)", got.Len(), b.Len())
	}
}

// A single line over the limit is cut between characters and marked; the
// lines after it can still be reached.
func TestReadFileOneHugeLine(t *testing.T) {
	out, err := readWith(t, strings.Repeat("é", 1000)+"\nlast\n", `{"path":"f.txt"}`, 101)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out) {
		t.Error("cut in the middle of a character")
	}
	if !strings.Contains(out, "... [truncated 1900 bytes]") || !strings.HasSuffix(out, "[lines 1-1 of 2; continue with start_line 2]") {
		t.Errorf("got %q", out[80:])
	}
}

func TestReadFileOffersItsParts(t *testing.T) {
	p := string((&readFileTool{ws: &Workspace{}}).Parameters())
	if !json.Valid([]byte(p)) || !strings.Contains(p, "start_line") || !strings.Contains(p, "max_lines") {
		t.Errorf("parameters: %s", p)
	}
}

func TestReadLineThatFitsWithoutItsLineBreak(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), MaxOutput: 10}
	if err := os.WriteFile(filepath.Join(ws.Root, "f.txt"), []byte("0123456789\r\nab\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := (&readFileTool{ws: ws}).Execute(context.Background(), json.RawMessage(`{"path":"f.txt"}`))
	if err != nil || out != "0123456789\r\n[lines 1-1 of 2; continue with start_line 2]" {
		t.Errorf("%q, %v", out, err)
	}
}
