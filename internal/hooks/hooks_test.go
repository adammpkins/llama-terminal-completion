package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the hook program: a hook command is this test binary
// with "hook-helper <mode> [file]".
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "hook-helper" {
		in, _ := io.ReadAll(os.Stdin)
		switch os.Args[2] {
		case "record":
			_ = os.WriteFile(os.Args[3], in, 0o600)
		case "deny":
			fmt.Fprintln(os.Stderr, "secrets are off limits")
			os.Exit(2)
		case "crash":
			fmt.Fprintln(os.Stderr, "boom")
			os.Exit(1)
		case "sleep":
			time.Sleep(20 * time.Second)
		case "say":
			fmt.Println("lint: 2 warnings")
		case "flood":
			fmt.Print(strings.Repeat("x", 100000))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(args ...string) []string {
	return append([]string{os.Args[0], "hook-helper"}, args...)
}

func call(tool string) Call {
	return Call{Tool: tool, Args: json.RawMessage(`{"path":"a.txt"}`), Risk: "write"}
}

func TestPreAllowsAndSendsJSONOnStdin(t *testing.T) {
	out := filepath.Join(t.TempDir(), "in.json")
	s := &Set{PreTool: []Hook{{Name: "rec", Command: helper("record", out)}}}
	if err := s.Pre(context.Background(), call("write_file")); err != nil {
		t.Fatalf("Pre = %v, want nil", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Event string            `json:"event"`
		Tool  string            `json:"tool"`
		Args  map[string]string `json:"args"`
		Risk  string            `json:"risk"`
		CWD   string            `json:"cwd"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("stdin was not JSON: %v\n%s", err, data)
	}
	if got.Event != "pre_tool" || got.Tool != "write_file" || got.Args["path"] != "a.txt" || got.Risk != "write" || got.CWD == "" {
		t.Errorf("payload = %+v", got)
	}
}

func TestPreDenyStopsAtFirstDenial(t *testing.T) {
	out := filepath.Join(t.TempDir(), "in.json")
	s := &Set{PreTool: []Hook{{Name: "guard", Command: helper("deny")}, {Name: "later", Command: helper("record", out)}}}
	err := s.Pre(context.Background(), call("write_file"))
	if err == nil || !strings.Contains(err.Error(), "guard") || !strings.Contains(err.Error(), "secrets are off limits") {
		t.Fatalf("err = %v, want the hook name and its stderr", err)
	}
	if _, serr := os.Stat(out); serr == nil {
		t.Error("a hook after the denial still ran")
	}
}

func TestPreFailsClosedUnlessOnErrorAllow(t *testing.T) {
	for name, cmd := range map[string][]string{
		"crash":   helper("crash"),
		"missing": {filepath.Join(t.TempDir(), "no-such-program")},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Set{PreTool: []Hook{{Name: "h", Command: cmd}}}
			if err := s.Pre(context.Background(), call("write_file")); err == nil {
				t.Error("a broken pre hook must block the tool")
			}
			s.PreTool[0].OnError = "allow"
			if err := s.Pre(context.Background(), call("write_file")); err != nil {
				t.Errorf("on_error allow: err = %v", err)
			}
		})
	}
}

func TestPreTimesOut(t *testing.T) {
	s := &Set{PreTool: []Hook{{Name: "slow", Command: helper("sleep"), TimeoutSeconds: 1}}}
	start := time.Now()
	err := s.Pre(context.Background(), call("write_file"))
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want a timeout", err)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestToolPatterns(t *testing.T) {
	s := &Set{PreTool: []Hook{{Name: "h", Tools: []string{"edit_file", "mcp_*"}, Command: helper("deny")}}}
	for tool, denied := range map[string]bool{"edit_file": true, "mcp_github": true, "read_file": false} {
		if err := s.Pre(context.Background(), call(tool)); (err != nil) != denied {
			t.Errorf("%s: err = %v, want denied = %v", tool, err, denied)
		}
	}
}

func TestPostReturnsOutputAndNeverFails(t *testing.T) {
	out := filepath.Join(t.TempDir(), "in.json")
	s := &Set{PostTool: []Hook{
		{Name: "lint", Command: helper("say")},
		{Name: "bad", Command: helper("crash")},
		{Name: "rec", Command: helper("record", out)},
	}}
	c := call("edit_file")
	c.Result, c.Error = "edited", "partial"
	got := s.Post(context.Background(), c)
	for _, want := range []string{"lint", "lint: 2 warnings", "bad", "boom"} {
		if !strings.Contains(got, want) {
			t.Errorf("Post = %q, want it to contain %q", got, want)
		}
	}
	data, _ := os.ReadFile(out)
	for _, want := range []string{`"event":"post_tool"`, `"result":"edited"`, `"error":"partial"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("payload %s lacks %s", data, want)
		}
	}
	if got := (&Set{PostTool: []Hook{{Name: "f", Command: helper("flood")}}}).Post(context.Background(), c); len(got) > 5000 || !strings.Contains(got, "truncated") {
		t.Errorf("flood gave %d bytes, want at most 5000 and a truncation marker", len(got))
	}
}

func TestNilSetDoesNothing(t *testing.T) {
	var s *Set
	if !s.Empty() || s.Pre(context.Background(), call("x")) != nil || s.Post(context.Background(), call("x")) != "" {
		t.Error("a nil set must be empty and do nothing")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "hooks.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if s, err := Load(filepath.Join(dir, "none.yaml")); err != nil || !s.Empty() {
		t.Errorf("a missing file: set %+v, err %v; want empty and nil", s, err)
	}
	s, err := Load(write("pre_tool:\n  - name: g\n    tools: [write_file]\n    command: [guard, --strict]\n    timeout_seconds: 5\n    on_error: allow\npost_tool:\n  - command: [lint]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if h := s.PreTool[0]; h.Name != "g" || h.Command[1] != "--strict" || h.TimeoutSeconds != 5 || h.OnError != "allow" {
		t.Errorf("hook = %+v", h)
	}
	if s.PostTool[0].Name != "lint" {
		t.Errorf("an unnamed hook takes its program name, got %q", s.PostTool[0].Name)
	}
	for name, body := range map[string]string{
		"no command":    "pre_tool:\n  - name: g\n",
		"bad on_error":  "pre_tool:\n  - command: [g]\n    on_error: maybe\n",
		"bad pattern":   "pre_tool:\n  - command: [g]\n    tools: [\"[\"]\n",
		"unknown field": "pre_tol:\n  - command: [g]\n",
		"bad timeout":   "pre_tool:\n  - command: [g]\n    timeout_seconds: -1\n",
	} {
		if _, err := Load(write(body)); err == nil {
			t.Errorf("%s: Load accepted it", name)
		}
	}
}
