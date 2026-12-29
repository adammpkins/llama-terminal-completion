package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// acpEditor plays the editor on the other end of the pipes.
type acpEditor struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan map[string]any
	done  chan error
	next  int
}

func startACP(t *testing.T) *acpEditor {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	acpCmd.SetIn(inR)
	acpCmd.SetOut(outW)
	e := &acpEditor{t: t, in: inW, lines: make(chan map[string]any, 100), done: make(chan error, 1)}
	go func() {
		err := runACP(acpCmd, nil)
		_ = outW.Close()
		e.done <- err
	}()
	go func() {
		defer close(e.lines)
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("not JSON: %q", sc.Text())
			}
			e.lines <- m
		}
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		if err := <-e.done; err != nil {
			t.Errorf("lt acp ended with %v", err)
		}
		acpCmd.SetIn(nil)
		acpCmd.SetOut(nil)
	})
	return e
}

func (e *acpEditor) send(v map[string]any) {
	e.t.Helper()
	v["jsonrpc"] = "2.0"
	b, err := json.Marshal(v)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.in.Write(append(b, '\n')); err != nil {
		e.t.Fatal(err)
	}
}

func (e *acpEditor) read() map[string]any {
	e.t.Helper()
	select {
	case m := <-e.lines:
		return m
	case <-time.After(20 * time.Second):
		e.t.Fatal("no answer from lt acp")
		return nil
	}
}

// call sends a request and returns its answer and the messages before it. A
// permission request is answered with the option allow.
func (e *acpEditor) call(method string, params map[string]any, allow string) (answer map[string]any, before string) {
	e.t.Helper()
	e.next++
	id := fmt.Sprintf("editor-%d", e.next)
	e.send(map[string]any{"id": id, "method": method, "params": params})
	for {
		m := e.read()
		if m["id"] == id {
			return m, before
		}
		b, _ := json.Marshal(m)
		before += string(b) + "\n"
		if m["method"] == "session/request_permission" {
			e.send(map[string]any{"id": m["id"], "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": allow}}})
		}
	}
}

func (e *acpEditor) session(dir string) string {
	e.t.Helper()
	m, _ := e.call("session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, "")
	res, ok := m["result"].(map[string]any)
	if !ok {
		e.t.Fatalf("session/new answered %v", m)
	}
	return res["sessionId"].(string)
}

func prompt(session, text string) map[string]any {
	return map[string]any{"sessionId": session, "prompt": []any{map[string]any{"type": "text", "text": text}}}
}

func stopReason(m map[string]any) any {
	res, _ := m["result"].(map[string]any)
	return res["stopReason"]
}

func TestACPCmdWorksInTheSessionsFolder(t *testing.T) {
	bodies, _ := agentSandbox(t,
		toolCall("read_file", `{"path":"note.txt"}`), toolCall("run_command", `{"command":"git hash-object only-in-a.txt"}`), answer("read it"),
		toolCall("read_file", `{"path":"note.txt"}`), answer("read the other"))
	put(t, "note.txt", "PROCESS-FOLDER")
	a, b := t.TempDir(), t.TempDir()
	put(t, filepath.Join(a, "note.txt"), "FOLDER-A")
	put(t, filepath.Join(a, "only-in-a.txt"), "x")
	put(t, filepath.Join(a, "AGENTS.md"), "RULES-OF-A")
	put(t, filepath.Join(b, "note.txt"), "FOLDER-B")

	e := startACP(t)
	if m, _ := e.call("initialize", map[string]any{"protocolVersion": 1}, ""); m["result"] == nil {
		t.Fatalf("initialize answered %v", m)
	}
	first, second := e.session(a), e.session(b)
	m, before := e.call("session/prompt", prompt(first, "read the note"), "allow-once")
	if stopReason(m) != "end_turn" {
		t.Fatalf("answer = %v", m)
	}
	path, _ := json.Marshal(filepath.Join(a, "note.txt"))
	for _, want := range []string{`"read it"`, `"kind":"read"`, `"kind":"execute"`, `"locations":[{"path":` + string(path) + `}]`, `"status":"completed"`} {
		if !strings.Contains(before, want) {
			t.Errorf("updates lack %s:\n%s", want, before)
		}
	}
	if strings.Contains(before, `"status":"failed"`) {
		t.Errorf("the command did not run in the session's folder:\n%s", before)
	}
	if !strings.Contains((*bodies)[0], "RULES-OF-A") || !strings.Contains((*bodies)[1], "FOLDER-A") {
		t.Error("the agent does not see the session's folder")
	}
	if m, _ := e.call("session/prompt", prompt(second, "read the note"), ""); stopReason(m) != "end_turn" {
		t.Fatalf("answer = %v", m)
	}
	if req := (*bodies)[4]; !strings.Contains(req, "FOLDER-B") || strings.Contains(req, "FOLDER-A") || strings.Contains(req, "RULES-OF-A") {
		t.Errorf("the second session is not separate: %s", req)
	}
}

func TestACPCmdAsksBeforeWriting(t *testing.T) {
	bodies, _ := agentSandbox(t,
		toolCall("write_file", `{"path":"x.txt","content":"d"}`), answer("ok"),
		toolCall("write_file", `{"path":"x.txt","content":"d"}`), answer("ok"))
	cfg.ConfirmCommands = false // the editor asks all the same
	dir := t.TempDir()
	e := startACP(t)
	id := e.session(dir)
	_, before := e.call("session/prompt", prompt(id, "write"), "reject-once")
	if !strings.Contains(before, "session/request_permission") || !strings.Contains(before, `"status":"failed"`) {
		t.Errorf("updates = %s", before)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); err == nil {
		t.Error("a refused write happened")
	}
	if !strings.Contains((*bodies)[1], "declined") {
		t.Errorf("the model was not told: %s", (*bodies)[1])
	}
	e.call("session/prompt", prompt(id, "again"), "allow-once")
	if got, err := os.ReadFile(filepath.Join(dir, "x.txt")); err != nil || string(got) != "d" {
		t.Errorf("after allowing: %q, %v", got, err)
	}
}

func TestACPCmdCancelThenGoOn(t *testing.T) {
	agentSandbox(t)
	started, release := make(chan struct{}, 1), make(chan struct{})
	var last string
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests++
		if requests == 1 {
			started <- struct{}{}
			<-release
			return
		}
		last = string(body)
		_, _ = io.WriteString(w, answer("here again"))
	}))
	defer srv.Close()
	defer close(release)
	cfg.BaseURL = srv.URL

	e := startACP(t)
	id := e.session(t.TempDir())
	e.send(map[string]any{"id": "slow", "method": "session/prompt", "params": prompt(id, "FIRST-QUESTION")})
	<-started
	e.send(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": id}})
	if m := e.read(); m["id"] != "slow" || stopReason(m) != "cancelled" {
		t.Fatalf("after cancel: %v", m)
	}
	if m, before := e.call("session/prompt", prompt(id, "SECOND-QUESTION"), ""); stopReason(m) != "end_turn" || !strings.Contains(before, "here again") {
		t.Errorf("the session is stuck after a cancel: %v", m)
	}
	if !strings.Contains(last, "SECOND-QUESTION") || strings.Contains(last, "FIRST-QUESTION") {
		t.Errorf("request after the cancel = %s", last)
	}
}

func TestACPCmdFailures(t *testing.T) {
	same := toolCall("read_file", `{"path":"a.txt"}`)
	bodies, _ := agentSandbox(t, same, same, same, same, same, same, answer("fine now"))
	dir := t.TempDir()
	put(t, filepath.Join(dir, "a.txt"), "x")
	e := startACP(t)
	if m, _ := e.call("session/new", map[string]any{"cwd": filepath.Join(dir, "missing")}, ""); m["error"] == nil {
		t.Errorf("a missing folder gave %v", m)
	}
	id := e.session(dir)
	if m, _ := e.call("session/prompt", prompt(id, "loop"), ""); stopReason(m) != "max_turn_requests" {
		t.Errorf("a stopped loop gave %v", m)
	}
	if m, _ := e.call("session/prompt", prompt(id, "go on"), ""); stopReason(m) != "end_turn" {
		t.Fatalf("after a stopped loop: %v", m)
	}
	// Every call in the history needs a result, or servers refuse it.
	req := (*bodies)[6]
	if calls, results := strings.Count(req, `"tool_calls":`), strings.Count(req, `"role":"tool"`); calls != 6 || results != 6 {
		t.Errorf("%d calls and %d results in %s", calls, results, req)
	}
}
