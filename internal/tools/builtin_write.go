package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/textenc"
)

// Change is what a call of a file-writing tool would do to one file.
type Change struct {
	Path     string // as the model wrote it
	Old, New string // the whole text; Old is empty for a new file
	Note     string // extra remark for the result, e.g. when matching was lenient

	abs    string
	exists bool
	enc    textenc.Encoding // how the file stores its text
}

// Planner is implemented by tools that change one file and can say beforehand
// what the change is. Plan writes nothing.
type Planner interface {
	Plan(args json.RawMessage) (*Change, error)
}

// Check returns an error when the file is no longer what the change was
// computed from.
func (c *Change) Check() error {
	data, err := os.ReadFile(c.abs)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", c.Path, err)
	}
	if (err == nil) != c.exists || textenc.Text(data) != c.Old {
		return fmt.Errorf("%s changed while the user was reviewing; nothing was written", c.Path)
	}
	return nil
}

// Write stores text, usually a part of the change, in the file, unless Check
// refuses.
func (c *Change) Write(text string) error {
	if err := c.Check(); err != nil {
		return err
	}
	return c.store(text)
}

func (c *Change) store(text string) error {
	data, err := c.enc.Encode(text)
	if err != nil {
		return fmt.Errorf("write %s: %w", c.Path, err)
	}
	return writeWithParents(c.abs, c.Path, data)
}

// writeFileTool creates or overwrites a file within the workspace.
type writeFileTool struct{ ws *Workspace }

func (t *writeFileTool) Name() string { return "write_file" }
func (t *writeFileTool) Description() string {
	return "Create or overwrite a file with the given content."
}
func (t *writeFileTool) Risk() RiskLevel { return RiskWrite }
func (t *writeFileTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Path to the file, relative to the working directory."},
			"content": {"type": "string", "description": "Full file content to write."}
		},
		"required": ["path", "content"]
	}`)
}

// Plan implements Planner.
func (t *writeFileTool) Plan(args json.RawMessage) (*Change, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	abs, err := t.ws.resolve(a.Path)
	if err != nil {
		return nil, err
	}
	c := &Change{Path: a.Path, New: a.Content, abs: abs}
	data, err := os.ReadFile(abs)
	switch {
	case err == nil:
		c.exists = true
		c.Old, c.enc = textenc.Decode(data)
		if mostlyCRLF(c.Old) && !strings.Contains(c.New, "\r\n") {
			// Models write "\n" whatever the file has.
			c.New = strings.ReplaceAll(c.New, "\n", "\r\n")
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read %s: %w", a.Path, err)
	}
	return c, nil
}

func (t *writeFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	c, err := t.Plan(args)
	if err != nil {
		return "", err
	}
	if c.abs, err = t.ws.resolveWrite(c.Path); err != nil {
		return "", err
	}
	if err := c.store(c.New); err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(c.New), c.Path), nil
}

func writeWithParents(abs, path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Errorf("create parent dirs: %w", err)
	}
	if err := os.WriteFile(abs, content, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// editFileTool replaces a literal string that occurs exactly once in a file.
type editFileTool struct{ ws *Workspace }

func (t *editFileTool) Name() string { return "edit_file" }
func (t *editFileTool) Description() string {
	return "Replace a piece of text, which must occur exactly once in the file, with new text."
}
func (t *editFileTool) Risk() RiskLevel { return RiskWrite }
func (t *editFileTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Path to the file, relative to the working directory."},
			"old": {"type": "string", "description": "Exact text to replace. It must occur exactly once in the file: include surrounding lines to make it unique."},
			"new": {"type": "string", "description": "Replacement text."}
		},
		"required": ["path", "old", "new"]
	}`)
}

// Plan implements Planner.
func (t *editFileTool) Plan(args json.RawMessage) (*Change, error) {
	var a struct {
		Path string `json:"path"`
		Old  string `json:"old"`
		New  string `json:"new"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	abs, err := t.ws.resolveWrite(a.Path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", a.Path, err)
	}
	content, enc := textenc.Decode(data)
	if a.Old == "" {
		return nil, fmt.Errorf("'old' must not be empty")
	}
	// Models write "\n" whatever the file has, so line endings do not count.
	text, old, repl := unixEndings(content), unixEndings(a.Old), unixEndings(a.New)
	if old == repl && a.Old != a.New {
		return nil, fmt.Errorf("'old' and 'new' differ only in their line endings, and edit_file keeps those of the file")
	}
	switch count := strings.Count(text, old); count {
	case 1:
		// unique match — proceed
	case 0:
		// small models fumble whitespace; try once more, line by line
		start, end, newRepl, err := forgivingMatch(a.Path, text, old, repl)
		if err != nil {
			return nil, err
		}
		if start < 0 {
			return nil, notFoundError(a.Path, text, old, repl)
		}
		edited := replaceKeepingEndings(content, start, text[start:end], newRepl)
		return &Change{Path: a.Path, Old: content, New: edited, Note: "matched although whitespace differed", abs: abs, exists: true, enc: enc}, nil
	default:
		return nil, fmt.Errorf("'old' text matches %d times in %s; include more surrounding context so it is unique", count, a.Path)
	}
	edited := replaceKeepingEndings(content, strings.Index(text, old), old, repl)
	return &Change{Path: a.Path, Old: content, New: edited, abs: abs, exists: true, enc: enc}, nil
}

// mostlyCRLF reports whether the line breaks of s are those of Windows.
func mostlyCRLF(s string) bool {
	crlf := strings.Count(s, "\r\n")
	return crlf > 0 && 2*crlf >= strings.Count(s, "\n")
}

func unixEndings(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// replaceKeepingEndings replaces old, found at byte offset at of content with
// its line endings unified, by repl. Bytes that both have in common stay as
// they are in the file, and new line breaks look like the others there.
func replaceKeepingEndings(content string, at int, old, repl string) string {
	start, end := fileOffset(content, at), fileOffset(content, at+len(old))
	around := content[start:end]
	if !strings.Contains(around, "\n") {
		around = content
	}
	for old != "" && repl != "" && old[0] == repl[0] {
		old, repl, at = old[1:], repl[1:], at+1
	}
	for old != "" && repl != "" && old[len(old)-1] == repl[len(repl)-1] {
		old, repl = old[:len(old)-1], repl[:len(repl)-1]
	}
	if mostlyCRLF(around) {
		repl = strings.ReplaceAll(repl, "\n", "\r\n")
	}
	return content[:fileOffset(content, at)] + repl + content[fileOffset(content, at+len(old)):]
}

// fileOffset turns an offset into unixEndings(content) into one into content.
// Next to a line break it is the place before the whole of it.
func fileOffset(content string, n int) int {
	i := 0
	for ; n > 0; n-- {
		if strings.HasPrefix(content[i:], "\r\n") {
			i++
		}
		i++
	}
	return i
}

func (t *editFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	c, err := t.Plan(args)
	if err != nil {
		return "", err
	}
	if err := c.store(c.New); err != nil {
		return "", err
	}
	var a struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	out := fmt.Sprintf("Edited %s\n%s", c.Path, PreviewEdit(a.Old, a.New))
	if c.Note != "" {
		out += "\n(" + c.Note + ")"
	}
	return out, nil
}

// PreviewEdit returns a short unified-style preview of an edit for confirmation
// prompts. It is best-effort and used by the agent's ConfirmFunc.
func PreviewEdit(old, new string) string {
	var b strings.Builder
	b.WriteString("- " + strings.ReplaceAll(strings.TrimRight(old, "\n"), "\n", "\n- ") + "\n")
	b.WriteString("+ " + strings.ReplaceAll(strings.TrimRight(new, "\n"), "\n", "\n+ "))
	return b.String()
}
