package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/textenc"
)

// readFileTool reads a UTF-8 text file within the workspace. Files longer
// than the output limit are served in parts; the footer points at the rest.
type readFileTool struct{ ws *Workspace }

func (t *readFileTool) Name() string { return "read_file" }
func (t *readFileTool) Description() string {
	return "Read a text file; long files are returned in parts."
}
func (t *readFileTool) Risk() RiskLevel { return RiskRead }
func (t *readFileTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Path to the file, relative to the working directory."},
			"start_line": {"type": "integer", "description": "First line to return, counted from 1. Omit to start at line 1."},
			"max_lines": {"type": "integer", "description": "How many lines to return. Omit to read as far as fits."}
		},
		"required": ["path"]
	}`)
}

func (t *readFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		MaxLines  int    `json:"max_lines"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	if a.StartLine < 0 {
		return "", fmt.Errorf("start_line must be zero or positive")
	}
	if a.MaxLines < 0 {
		return "", fmt.Errorf("max_lines must be zero or positive")
	}
	abs, err := t.ws.resolve(a.Path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", a.Path, err)
	}
	content := textenc.Text(data)
	if content == "" {
		return "(empty file)", nil
	}
	lines := splitLines(content)
	n := len(lines)
	start := a.StartLine
	if start == 0 {
		start = 1
	}
	if start > n {
		return "", fmt.Errorf("%s has %d lines; start_line %d is past the end", a.Path, n, start)
	}
	// Without a range, a file that fits is returned exactly as stored.
	if a.StartLine == 0 && a.MaxLines == 0 && len(content) <= t.ws.maxOutput() {
		return content, nil
	}
	end := n
	if a.MaxLines > 0 && a.MaxLines < n-start+1 {
		end = start + a.MaxLines - 1
	}
	max := t.ws.maxOutput()
	var body strings.Builder
	last := start
	if lineBytesNoBreak(lines[start-1]) > max {
		// The first line alone exceeds the limit: give its beginning, cut on
		// a character boundary, and resume with the next line.
		cut := utf8BackBoundary(lines[start-1], max)
		body.WriteString(lines[start-1][:cut])
		fmt.Fprintf(&body, "\n... [truncated %d bytes]", lineBytesNoBreak(lines[start-1])-cut)
	} else {
		for i := start; i <= end; i++ {
			line := lines[i-1]
			if i > start && body.Len()+len(line) > max {
				break
			}
			body.WriteString(line)
			last = i
		}
	}
	var footer string
	if last < n {
		footer = fmt.Sprintf("[lines %d-%d of %d; continue with start_line %d]", start, last, n, last+1)
	} else {
		footer = fmt.Sprintf("[lines %d-%d of %d; end of file]", start, last, n)
	}
	if !strings.HasSuffix(body.String(), "\n") {
		body.WriteByte('\n')
	}
	body.WriteString(footer)
	return body.String(), nil
}

// splitLines breaks s into lines, keeping each line's terminator; a final
// line without one still counts.
func splitLines(s string) []string {
	parts := strings.SplitAfter(s, "\n")
	if s[len(s)-1] == '\n' {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// utf8BackBoundary is the longest prefix of s of at most max bytes that ends
// on a character boundary.
func utf8BackBoundary(s string, max int) int {
	if max >= len(s) {
		return len(s)
	}
	i := max
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// lineBytesNoBreak is the byte length of a line without its line break.
func lineBytesNoBreak(line string) int {
	switch {
	case strings.HasSuffix(line, "\r\n"):
		return len(line) - 2
	case strings.HasSuffix(line, "\n"):
		return len(line) - 1
	default:
		return len(line)
	}
}

// listDirTool lists the entries of a directory within the workspace.
type listDirTool struct{ ws *Workspace }

func (t *listDirTool) Name() string { return "list_dir" }
func (t *listDirTool) Description() string {
	return "List the files and subdirectories of a directory."
}
func (t *listDirTool) Risk() RiskLevel { return RiskRead }
func (t *listDirTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Directory path, relative to the working directory. Defaults to '.'."}
		}
	}`)
}

func (t *listDirTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	if a.Path == "" {
		a.Path = "."
	}
	abs, err := t.ws.resolve(a.Path)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", a.Path, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += string(filepath.Separator)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "(empty directory)", nil
	}
	return t.ws.truncate(strings.Join(names, "\n")), nil
}
