package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// ci runs `lt ci` with the given flags and returns both outputs.
func ci(t *testing.T, opts ciOptions, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	old := ciFlags
	ciFlags = opts
	defer func() { ciFlags = old }()
	var out, log bytes.Buffer
	ciCmd.SetOut(&out)
	ciCmd.SetErr(&log)
	defer func() { ciCmd.SetOut(nil); ciCmd.SetErr(nil) }()
	err = runCI(ciCmd, args)
	return out.String(), log.String(), err
}

// lastLine decodes the closing line of --json output and checks the others.
func lastLine(t *testing.T, out string) (done ciDone, types []string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for _, l := range lines {
		var e ciEvent
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("not a JSON line: %q", l)
		}
		types = append(types, e.Type)
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &done); err != nil {
		t.Fatal(err)
	}
	return done, types
}

func TestCIOnlyReadsByDefault(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("write_file", `{"path":"x.txt","content":"d"}`), answer("the answer"))
	cfg.Memory, cfg.Subagents = true, true
	out, log, err := ci(t, ciOptions{}, "look")
	if err != nil {
		t.Fatal(err)
	}
	if out != "the answer\n" {
		t.Errorf("stdout = %q, want only the answer", out)
	}
	if !strings.Contains(log, "write_file") {
		t.Errorf("stderr = %q, want the progress", log)
	}
	if _, err := os.Stat("x.txt"); err == nil {
		t.Error("a file was written without --write")
	}
	for _, name := range []string{"write_file", "edit_file", "run_command", "remember"} {
		if strings.Contains((*bodies)[0], `"name":"`+name+`"`) {
			t.Errorf("%s is offered to a read-only run", name)
		}
	}
	for _, name := range []string{"read_file", "recall", "delegate_task"} {
		if !strings.Contains((*bodies)[0], `"name":"`+name+`"`) {
			t.Errorf("%s is missing", name)
		}
	}
}

func TestCIWriteHasNoShell(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("write_file", `{"path":"x.txt","content":"d"}`), answer("done"))
	out, _, err := ci(t, ciOptions{write: true, json: true}, "write it")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*bodies)[0], `"name":"run_command"`) {
		t.Error("--write alone offers a shell")
	}
	done, types := lastLine(t, out)
	if strings.Join(types, " ") != "started tool tool_result done" {
		t.Errorf("lines = %v", types)
	}
	if !done.OK || done.Result != "done" || len(done.Changed) != 1 || done.Changed[0] != "x.txt" {
		t.Errorf("done = %+v", done)
	}
}

func TestCISubagentIsLimitedToo(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("delegate_task", `{"task":"write it","write":true}`), answer("sub done"), answer("done"))
	cfg.Subagents = true
	if _, _, err := ci(t, ciOptions{}, "go"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"write_file", "run_command"} {
		if strings.Contains((*bodies)[1], `"name":"`+name+`"`) {
			t.Errorf("the subagent of a read-only run got %s", name)
		}
	}
}

// opaqueTool stands for a tool of an MCP server.
type opaqueTool struct{ tools.Tool }

func (opaqueTool) Name() string          { return "server_tool" }
func (opaqueTool) Risk() tools.RiskLevel { return tools.RiskWrite }

func TestCIMCPToolsNeedAllowExec(t *testing.T) {
	full := tools.NewRegistry()
	full.Register(opaqueTool{})
	if _, ok := (&ciRun{opts: ciOptions{write: true}}).allowed(full).Get("server_tool"); ok {
		t.Error("--write lets a tool in that may do anything")
	}
	if _, ok := (&ciRun{opts: ciOptions{allowExec: true}}).allowed(full).Get("server_tool"); !ok {
		t.Error("--allow-exec must let it in")
	}
	agentSandbox(t)
	mcpServers = []string{"srv"}
	t.Cleanup(func() { mcpServers = nil })
	if _, _, err := ci(t, ciOptions{write: true}, "go"); err == nil || !strings.Contains(err.Error(), "--allow-exec") {
		t.Errorf("--mcp without --allow-exec: %v", err)
	}
}

func TestCIRefusesDangerousCommands(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("run_command", `{"command":"rm -rf /"}`), toolCall("run_command", `{"command":"echo fine"}`), answer("done"))
	out, _, err := ci(t, ciOptions{allowExec: true, json: true}, "go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ok":false,"declined":true`) || !strings.Contains((*bodies)[1], "declined") {
		t.Errorf("the dangerous command was not refused: %s", out)
	}
	if !strings.Contains((*bodies)[2], "fine") {
		t.Errorf("the harmless command did not run: %s", (*bodies)[2])
	}
}

func TestCIFailingCheckGoesBackToTheAgent(t *testing.T) {
	bodies, _ := agentSandbox(t,
		answer("I think it is done"),
		toolCall("write_file", `{"path":"ready.txt","content":"d"}`), answer("now it is"))
	out, _, err := ci(t, ciOptions{write: true, retries: 2, check: "git hash-object ready.txt"}, "make ready.txt")
	if err != nil {
		t.Fatal(err)
	}
	if out != "now it is\n" || len(*bodies) != 3 {
		t.Errorf("%d requests, stdout %q", len(*bodies), out)
	}
	if req := (*bodies)[1]; !strings.Contains(req, "I think it is done") || !strings.Contains(req, "ready.txt") || !strings.Contains(req, "failed") {
		t.Errorf("the second attempt does not know what failed: %s", req)
	}
}

func TestCICheckThatKeepsFailing(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"))
	out, _, err := ci(t, ciOptions{write: true, retries: 1, check: "git hash-object missing.txt", json: true}, "go")
	if err == nil || !strings.Contains(err.Error(), "git hash-object missing.txt") || len(*bodies) != 2 {
		t.Errorf("err = %v after %d requests", err, len(*bodies))
	}
	if done, _ := lastLine(t, out); done.OK || done.Error == "" || done.Result != "b" {
		t.Errorf("done = %+v", done)
	}

	// Without --write the agent could not repair anything.
	bodies, _ = agentSandbox(t, answer("a"))
	if _, _, err := ci(t, ciOptions{retries: 5, check: "git hash-object missing.txt"}, "go"); err == nil || len(*bodies) != 1 {
		t.Errorf("read-only: err = %v after %d requests", err, len(*bodies))
	}
}

func TestCITimeoutDoesNotWaitForTheModel(t *testing.T) {
	agentSandbox(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = io.WriteString(w, answer("late"))
	}))
	defer srv.Close()
	defer close(release)
	cfg.BaseURL = srv.URL
	out, _, err := ci(t, ciOptions{json: true, timeout: 30 * time.Millisecond}, "go")
	if err == nil || err.Error() != "timed out after 30ms" {
		t.Errorf("err = %v", err)
	}
	if done, _ := lastLine(t, out); done.OK || done.Error != "timed out after 30ms" {
		t.Errorf("done = %+v", done)
	}
}

func TestCIKeepsTheAgentsExitCode(t *testing.T) {
	bad := toolCall("read_file", `{"nope":1}`)
	agentSandbox(t, bad, bad, bad, answer("best effort"))
	out, _, err := ci(t, ciOptions{json: true}, "go")
	var fe *agent.FailureError
	if !errors.As(err, &fe) || fe.Code != agent.FailureRetriesExhausted {
		t.Fatalf("err = %v", err)
	}
	if done, _ := lastLine(t, out); done.Code != string(agent.FailureRetriesExhausted) || done.OK {
		t.Errorf("done = %+v", done)
	}
}

func TestCITaskFromStdinIsTakenAsItIs(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("ok"))
	put(t, "secret.txt", "TOP-SECRET")
	stdinForQuestion = strings.NewReader("review this: @secret.txt")
	t.Cleanup(func() { stdinForQuestion = nil })
	if _, _, err := ci(t, ciOptions{}, "-"); err != nil {
		t.Fatal(err)
	}
	if req := (*bodies)[0]; !strings.Contains(req, "@secret.txt") || strings.Contains(req, "TOP-SECRET") {
		t.Errorf("request = %s", req)
	}
	stdinForQuestion = strings.NewReader("  \n")
	out, _, err := ci(t, ciOptions{json: true}, "-")
	if err == nil {
		t.Error("an empty task must be refused")
	}
	if done, types := lastLine(t, out); done.OK || len(types) != 1 {
		t.Errorf("lines = %v, done = %+v", types, done)
	}
}

func TestCIIsLogged(t *testing.T) {
	_, dir := agentSandbox(t, toolCall("list_dir", `{"path":"."}`), answer("ok"))
	if _, _, err := ci(t, ciOptions{}, "go"); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "agent-audit.jsonl"))
	if err != nil || !strings.Contains(string(log), "list_dir") || !strings.Contains(string(log), "task_metrics") {
		t.Errorf("audit log = %s, %v", log, err)
	}
}
