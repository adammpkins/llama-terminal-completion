package tools

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Workspace bounds filesystem tools to a root directory unless AllowOutside is
// set. It is shared by the read/write/list tools.
type Workspace struct {
	Root         string
	AllowOutside bool
	// Shell is the shell used by the run_command tool (passed to shellrun).
	Shell string
	// MaxOutput caps the byte length of any single tool result fed back to the
	// model; 0 means use defaultMaxOutput.
	MaxOutput int
	// CommandTimeout caps how long run_command may take when the model does not
	// ask for something else; 0 means the default of two minutes.
	CommandTimeout time.Duration
}

const (
	defaultMaxOutput      = 16 * 1024
	defaultCommandTimeout = 2 * time.Minute
	maxCommandTimeout     = 10 * time.Minute
)

// resolve turns a (possibly relative) path into an absolute one and enforces
// the workspace boundary.
func (w *Workspace) resolve(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(w.Root, path)
	}
	abs = filepath.Clean(abs)
	if !w.AllowOutside {
		if !inside(filepath.Clean(w.Root), abs) {
			return "", fmt.Errorf("path %q is outside the workspace (use --allow-outside to permit)", path)
		}
		if _, err := w.followLinks(abs); err != nil {
			return "", fmt.Errorf("path %q: %w (use --allow-outside to permit)", path, err)
		}
	}
	return abs, nil
}

func (w *Workspace) maxOutput() int {
	if w.MaxOutput > 0 {
		return w.MaxOutput
	}
	return defaultMaxOutput
}

// truncate caps s to the workspace's max output length, appending a marker.
func (w *Workspace) truncate(s string) string {
	max := w.maxOutput()
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n... [truncated %d bytes]", len(s)-max)
}

// commandTimeout resolves the limit for one run_command call: an explicit
// positive seconds wins, then the workspace setting, then the default; never
// more than ten minutes.
func (w *Workspace) commandTimeout(seconds int) time.Duration {
	d := defaultCommandTimeout
	if w.CommandTimeout > 0 {
		d = w.CommandTimeout
	}
	if seconds > 0 {
		d = time.Duration(seconds) * time.Second
	}
	if d > maxCommandTimeout {
		d = maxCommandTimeout
	}
	return d
}

// truncateMiddle caps s to the workspace's max output length, keeping the
// beginning and the end: test runners print the verdict last, so the end gets
// twice the room of the beginning. Cuts land on line breaks; a side without
// one in its room is cut between characters instead.
func (w *Workspace) truncateMiddle(s string) string {
	max := w.maxOutput()
	if len(s) <= max {
		return s
	}
	// The marker's width grows with the digit count of the bytes left out, so
	// reserve room for the widest marker plus the newlines around it.
	markerLen := len(fmt.Sprintf("... [truncated %d bytes]", len(s))) + 2
	head := (max - markerLen) / 3
	if head < 0 {
		head = 0
	}
	tail := max - markerLen - head
	if tail < 0 {
		tail = 0
	}
	if i := strings.LastIndexByte(s[:head], '\n'); i >= 0 {
		head = i + 1
	} else {
		for head > 0 && !utf8.RuneStart(s[head]) {
			head--
		}
	}
	tailStart := len(s) - tail
	if i := strings.IndexByte(s[tailStart:], '\n'); i >= 0 {
		tailStart += i + 1
	} else {
		for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
			tailStart++
		}
	}
	cut := tailStart - head
	marker := fmt.Sprintf("\n... [truncated %d bytes]\n", cut)
	if head > 0 && s[head-1] == '\n' {
		marker = strings.TrimPrefix(marker, "\n")
	}
	if tailStart == len(s) {
		marker = strings.TrimSuffix(marker, "\n")
	}
	return s[:head] + marker + s[tailStart:]
}

// DefaultRegistry builds a registry of the built-in tools bound to the given
// workspace. fetch is used by the web_fetch tool (injectable for tests).
func DefaultRegistry(ws *Workspace, fetch FetchFunc) *Registry {
	r := NewRegistry()
	r.Register(&readFileTool{ws: ws})
	r.Register(&listDirTool{ws: ws})
	r.Register(&grepTool{ws: ws})
	r.Register(&globTool{ws: ws})
	r.Register(&todoTool{})
	r.Register(&writeFileTool{ws: ws})
	r.Register(&editFileTool{ws: ws})
	r.Register(&runCommandTool{ws: ws})
	r.Register(&webFetchTool{ws: ws, fetch: fetch})
	r.Register(&webSearchTool{ws: ws})
	return r
}
