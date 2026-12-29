package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Change is what a call of a file-writing tool would do to one file.
type Change struct {
	Path     string // as the model wrote it
	Old, New string // the whole text; Old is empty for a new file

	abs    string
	exists bool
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
	if (err == nil) != c.exists || string(data) != c.Old {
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
	return writeWithParents(c.abs, c.Path, text)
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
		c.Old, c.exists = string(data), true
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read %s: %w", a.Path, err)
	}
	return c, nil
}

func (t *writeFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	abs, err := t.ws.resolveWrite(a.Path)
	if err != nil {
		return "", err
	}
	if err := writeWithParents(abs, a.Path, a.Content); err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(a.Content), a.Path), nil
}

func writeWithParents(abs, path, content string) error {
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Errorf("create parent dirs: %w", err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// editFileTool replaces the first occurrence of a literal string in a file.
type editFileTool struct{ ws *Workspace }

func (t *editFileTool) Name() string { return "edit_file" }
func (t *editFileTool) Description() string {
	return "Replace the first occurrence of an exact string in a file with new text."
}
func (t *editFileTool) Risk() RiskLevel { return RiskWrite }
func (t *editFileTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Path to the file, relative to the working directory."},
			"old": {"type": "string", "description": "Exact text to find (must be unique enough to locate)."},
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
	content := string(data)
	if a.Old == "" {
		return nil, fmt.Errorf("'old' must not be empty")
	}
	count := strings.Count(content, a.Old)
	switch count {
	case 0:
		return nil, fmt.Errorf("'old' text not found in %s", a.Path)
	case 1:
		// unique match — proceed
	default:
		return nil, fmt.Errorf("'old' text matches %d times in %s; include more surrounding context so it is unique", count, a.Path)
	}
	return &Change{Path: a.Path, Old: content, New: strings.Replace(content, a.Old, a.New, 1), abs: abs, exists: true}, nil
}

func (t *editFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	c, err := t.Plan(args)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(c.abs, []byte(c.New), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", c.Path, err)
	}
	var a struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	return fmt.Sprintf("Edited %s\n%s", c.Path, PreviewEdit(a.Old, a.New)), nil
}

// PreviewEdit returns a short unified-style preview of an edit for confirmation
// prompts. It is best-effort and used by the agent's ConfirmFunc.
func PreviewEdit(old, new string) string {
	var b strings.Builder
	b.WriteString("- " + strings.ReplaceAll(strings.TrimRight(old, "\n"), "\n", "\n- ") + "\n")
	b.WriteString("+ " + strings.ReplaceAll(strings.TrimRight(new, "\n"), "\n", "\n+ "))
	return b.String()
}
