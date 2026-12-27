package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestEdgeCases covers odd files, payloads and failures.
func TestEdgeCases(t *testing.T) {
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

func TestPostSilentSuccessAddsNothing(t *testing.T) {
	sh, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		sh, flag = "cmd", "/c"
	}
	s := &Set{PostTool: []Hook{{Name: "fmt", Command: []string{sh, flag, "exit 0"}}}}
	if got := s.Post(context.Background(), Call{Tool: "t"}); got != "" {
		t.Errorf("Post = %q, want nothing", got)
	}
}
