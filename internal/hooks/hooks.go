// Package hooks runs user commands before and after agent tool calls.
//
// Hooks are read only from the user's own config folder (see DefaultPath) and
// never from the project folder: a cloned repository must not be able to run
// commands on the machine of whoever checks it out.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// defaultTimeout applies when a hook leaves timeout_seconds at zero.
	defaultTimeout = 10 * time.Second
	// waitDelay bounds how long we wait on a dead hook's pipes, so a
	// grandchild that keeps them open cannot hang us.
	waitDelay = 2 * time.Second
	// outputLimit caps the stdout and stderr captured from one hook.
	outputLimit = 4096
)

// configDirFunc is a variable so tests can point DefaultPath elsewhere.
var configDirFunc = os.UserConfigDir

// Hook is one user command, run before or after a tool call.
type Hook struct {
	// Name identifies the hook in errors and output; an empty name takes
	// the program's base name at load time.
	Name string `yaml:"name"`
	// Tools lists glob patterns (path.Match syntax) of tools the hook
	// applies to; empty means every tool.
	Tools []string `yaml:"tools"`
	// Command is the argv to run directly, never through a shell.
	Command []string `yaml:"command"`
	// TimeoutSeconds bounds one run; 0 means the default of 10.
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// OnError is "", "block" or "allow" (pre hooks only): what to do when
	// the hook itself breaks. "" blocks.
	OnError string `yaml:"on_error"`
}

// Set holds the hooks that run before and after tool calls.
type Set struct {
	PreTool  []Hook `yaml:"pre_tool"`
	PostTool []Hook `yaml:"post_tool"`
}

// Empty reports whether the set holds no hooks. A nil set is empty.
func (s *Set) Empty() bool {
	return s == nil || (len(s.PreTool) == 0 && len(s.PostTool) == 0)
}

// Call describes the tool call that hooks react to. Args is the raw JSON
// argument object; Result and Error are filled in for post_tool events.
type Call struct {
	Tool   string
	Args   json.RawMessage
	Risk   string
	Result string
	Error  string
}

// DefaultPath returns the hooks file location, <user config dir>/lt/hooks.yaml,
// or "" when the user's config directory is unknown.
func DefaultPath() string {
	dir, err := configDirFunc()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "lt", "hooks.yaml")
}

// Load reads a hooks file. An empty path or a missing file gives an empty set
// and a nil error, as does an empty file.
func Load(path string) (*Set, error) {
	if path == "" {
		return &Set{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Set{}, nil
		}
		return nil, fmt.Errorf("read hooks %s: %w", path, err)
	}
	var s Set
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		if errors.Is(err, io.EOF) {
			return &Set{}, nil
		}
		return nil, fmt.Errorf("parse hooks %s: %w", path, err)
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// Pre runs the matching pre-tool hooks in order and stops at the first
// denial. A nil error means the tool call may proceed.
func (s *Set) Pre(ctx context.Context, c Call) error {
	if s == nil {
		return nil
	}
	for _, h := range s.PreTool {
		if !h.matches(c.Tool) {
			continue
		}
		_, stderr, err := h.run(ctx, "pre_tool", c)
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
			reason := strings.TrimSpace(stderr)
			if reason == "" {
				reason = "no reason given"
			}
			return fmt.Errorf("blocked by hook %q: %s", h.Name, reason)
		}
		if err == nil {
			continue
		}
		// The caller's own context ending is not the hook's fault.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if h.OnError == "allow" {
			continue
		}
		return fmt.Errorf("hook %q failed: %s", h.Name, failureDetail(err, stderr))
	}
	return nil
}

// Post runs all matching post-tool hooks and returns the text they ask to be
// added to the tool result, joined with newlines. It never fails; a broken
// hook reports itself in the returned text.
func (s *Set) Post(ctx context.Context, c Call) string {
	if s == nil {
		return ""
	}
	var parts []string
	for _, h := range s.PostTool {
		if !h.matches(c.Tool) {
			continue
		}
		stdout, stderr, err := h.run(ctx, "post_tool", c)
		switch {
		case err == nil && strings.TrimSpace(stdout) != "":
			parts = append(parts, fmt.Sprintf("[hook %s] %s", h.Name, strings.TrimSpace(stdout)))
		case err == nil:
			parts = append(parts, fmt.Sprintf("[hook %s] failed: no output", h.Name))
		default:
			parts = append(parts, fmt.Sprintf("[hook %s] failed: %s", h.Name, failureDetail(err, stderr)))
		}
	}
	return strings.Join(parts, "\n")
}

// validate checks every hook and fills in missing names, so callers can rely
// on Hook.Name being set.
func (s *Set) validate() error {
	for i := range s.PreTool {
		if err := validateHook(&s.PreTool[i]); err != nil {
			return err
		}
	}
	for i := range s.PostTool {
		if err := validateHook(&s.PostTool[i]); err != nil {
			return err
		}
	}
	return nil
}

func validateHook(h *Hook) error {
	if len(h.Command) == 0 || h.Command[0] == "" {
		name := h.Name
		if name == "" {
			name = "(unnamed)"
		}
		return fmt.Errorf("hook %q: command must start with a program name", name)
	}
	if h.Name == "" {
		h.Name = filepath.Base(h.Command[0])
	}
	for _, p := range h.Tools {
		if _, err := path.Match(p, ""); err != nil {
			return fmt.Errorf("hook %q: bad tool pattern %q: %v", h.Name, p, err)
		}
	}
	switch h.OnError {
	case "", "block", "allow":
	default:
		return fmt.Errorf("hook %q: on_error must be \"\", \"block\" or \"allow\", got %q", h.Name, h.OnError)
	}
	if h.TimeoutSeconds < 0 {
		return fmt.Errorf("hook %q: timeout_seconds must not be negative, got %d", h.Name, h.TimeoutSeconds)
	}
	return nil
}

// matches reports whether the hook applies to the named tool. A hook with no
// patterns applies to every tool.
func (h Hook) matches(tool string) bool {
	if len(h.Tools) == 0 {
		return true
	}
	for _, p := range h.Tools {
		if ok, _ := path.Match(p, tool); ok {
			return true
		}
	}
	return false
}

// run executes one hook with the event payload on stdin and returns its
// bounded stdout and stderr. The error is nil only for a clean exit 0; a
// timeout comes back as "timed out after Ns" and a cancelled caller context
// comes back as that context's error, so the two are told apart.
func (h Hook) run(ctx context.Context, event string, c Call) (string, string, error) {
	body, err := encodePayload(event, c)
	if err != nil {
		return "", "", fmt.Errorf("encode payload: %w", err)
	}
	secs := h.TimeoutSeconds
	if secs <= 0 {
		secs = int(defaultTimeout.Seconds())
	}
	deadline, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(deadline, h.Command[0], h.Command[1:]...)
	cmd.WaitDelay = waitDelay
	cmd.Stdin = bytes.NewReader(body)
	out := limitedWriter{limit: outputLimit}
	errs := limitedWriter{limit: outputLimit}
	cmd.Stdout = &out
	cmd.Stderr = &errs

	runErr := cmd.Run()
	switch {
	case runErr == nil:
	case ctx.Err() != nil:
		runErr = ctx.Err()
	case deadline.Err() == context.DeadlineExceeded:
		runErr = fmt.Errorf("timed out after %ds", secs)
	}
	return out.String(), errs.String(), runErr
}

// failureDetail renders a hook failure, appending trimmed stderr when the
// hook managed to say something.
func failureDetail(err error, stderr string) string {
	detail := err.Error()
	if s := strings.TrimSpace(stderr); s != "" {
		detail += ": " + s
	}
	return detail
}

// payload is the single JSON object a hook receives on stdin.
type payload struct {
	Event  string          `json:"event"`
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Risk   string          `json:"risk,omitempty"`
	CWD    string          `json:"cwd"`
	Result string          `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// encodePayload builds the hook stdin payload. Args that are empty or not
// valid JSON are sent as a JSON string so the payload always encodes.
func encodePayload(event string, c Call) ([]byte, error) {
	args := c.Args
	if len(args) == 0 || !json.Valid(args) {
		quoted, err := json.Marshal(string(c.Args))
		if err != nil {
			return nil, err
		}
		args = quoted
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	return json.Marshal(payload{
		Event:  event,
		Tool:   c.Tool,
		Args:   args,
		Risk:   c.Risk,
		CWD:    cwd,
		Result: c.Result,
		Error:  c.Error,
	})
}

// limitedWriter captures at most limit bytes; the rest is dropped without
// error so a chatty hook can neither exhaust memory nor stall the child.
type limitedWriter struct {
	buf   bytes.Buffer
	limit int
	trunc bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	room := w.limit - w.buf.Len()
	if room < 0 {
		room = 0
	}
	if len(p) > room {
		_, _ = w.buf.Write(p[:room])
		w.trunc = true
	} else {
		_, _ = w.buf.Write(p)
	}
	return len(p), nil
}

func (w *limitedWriter) String() string {
	if !w.trunc {
		return w.buf.String()
	}
	return w.buf.String() + "... [truncated]"
}

// TestZZSpecEdges is temporary spec verification; removed before finishing.
func TestZZSpecEdges(t *testing.T) {
	hlp := func(args ...string) []string { return append([]string{os.Args[0], "hook-helper"}, args...) }

	// Load("") and an empty file give an empty set and nil error.
	if s, err := Load(""); err != nil || !s.Empty() {
		t.Errorf(`Load(""): set %v, err %v`, s, err)
	}
	dir := t.TempDir()
	empty := filepath.Join(dir, "e.yaml")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Load(empty); err != nil || !s.Empty() {
		t.Errorf("Load(empty file): set %v, err %v", s, err)
	}

	// DefaultPath goes through configDirFunc; unknown dir gives "".
	old := configDirFunc
	defer func() { configDirFunc = old }()
	configDirFunc = func() (string, error) { return `C:\cfg`, nil }
	if got, want := DefaultPath(), filepath.Join(`C:\cfg`, "lt", "hooks.yaml"); got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
	configDirFunc = func() (string, error) { return "", errors.New("unknown") }
	if got := DefaultPath(); got != "" {
		t.Errorf("DefaultPath with unknown dir = %q, want empty", got)
	}

	// Empty args are sent as a JSON string; pre payload omits result/error.
	out := filepath.Join(t.TempDir(), "a.json")
	s := &Set{PreTool: []Hook{{Name: "r", Command: hlp("record", out)}}}
	if err := s.Pre(context.Background(), Call{Tool: "t"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	var p struct {
		Args string `json:"args"`
	}
	if err := json.Unmarshal(data, &p); err != nil || p.Args != "" {
		t.Errorf("empty args payload = %s (err %v)", data, err)
	}
	if strings.Contains(string(data), `"result"`) || strings.Contains(string(data), `"error"`) {
		t.Errorf("pre payload should omit result/error: %s", data)
	}

	// Invalid JSON args are sent as a JSON string.
	out2 := filepath.Join(t.TempDir(), "b.json")
	s.PreTool[0].Command = hlp("record", out2)
	if err := s.Pre(context.Background(), Call{Tool: "t", Args: json.RawMessage(`{oops`)}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(out2)
	var p2 struct {
		Args string `json:"args"`
	}
	if err := json.Unmarshal(data, &p2); err != nil || p2.Args != `{oops` {
		t.Errorf("invalid args payload = %s (err %v)", data, err)
	}

	// Pre ignores stdout of a successful hook.
	if err := (&Set{PreTool: []Hook{{Name: "say", Command: hlp("say")}}}).Pre(context.Background(), Call{Tool: "t"}); err != nil {
		t.Errorf("pre hook with stdout: %v", err)
	}

	// on_error "block" blocks just like "".
	s = &Set{PreTool: []Hook{{Name: "h", Command: []string{filepath.Join(t.TempDir(), "nope")}, OnError: "block"}}}
	if err := s.Pre(context.Background(), Call{Tool: "t"}); err == nil {
		t.Error("on_error block must block")
	}

	// Post never fails: a missing program yields a failed line.
	got := (&Set{PostTool: []Hook{{Name: "m", Command: []string{filepath.Join(t.TempDir(), "nope")}}}}).Post(context.Background(), Call{Tool: "t"})
	if !strings.Contains(got, `[hook m] failed:`) {
		t.Errorf("post with missing program = %q", got)
	}

	// The caller's own cancelled ctx comes back as that error, not a hook failure.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (&Set{PreTool: []Hook{{Name: "slow", Command: hlp("sleep"), TimeoutSeconds: 30}}}).Pre(ctx, Call{Tool: "t"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller ctx: err = %v, want context.Canceled", err)
	}

	// A denial with empty stderr says "no reason given".
	sh, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		sh, flag = "cmd", "/c"
	}
	err = (&Set{PreTool: []Hook{{Name: "silent", Command: []string{sh, flag, "exit 2"}}}}).Pre(context.Background(), Call{Tool: "t"})
	if want := `blocked by hook "silent": no reason given`; err == nil || err.Error() != want {
		t.Errorf("silent denial = %v, want %q", err, want)
	}

	// command: [""] is rejected.
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("pre_tool:\n  - command: [\"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil {
		t.Error("Load accepted an empty program name")
	}

	// Exact timeout message.
	err = (&Set{PreTool: []Hook{{Name: "slow", Command: hlp("sleep"), TimeoutSeconds: 1}}}).Pre(context.Background(), Call{Tool: "t"})
	if err == nil || !strings.Contains(err.Error(), "timed out after 1s") {
		t.Errorf("timeout message = %v", err)
	}
}
