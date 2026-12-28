package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

func TestPreToolCanBlockACall(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{toolCallResp("c1", "write_file", `{"path":"x.txt","content":"d"}`), finalResp("ok")})
	defer srv.Close()
	a, ws := newAgent(t, srv.URL)
	a.Confirm = func(string, string) (bool, error) { t.Error("asked the user about a blocked call"); return true, nil }
	var seen ToolCall
	a.PreTool = func(_ context.Context, c ToolCall) error { seen = c; return errors.New("blocked by policy") }
	a.PostTool = func(context.Context, ToolCall) string { t.Error("post hook ran for a blocked call"); return "" }
	var audit []AuditEntry
	a.Audit = func(e AuditEntry) { audit = append(audit, e) }
	var result Event
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult {
			result = e
		}
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws.Root, "x.txt")); err == nil {
		t.Error("the blocked tool ran")
	}
	if seen.Tool != "write_file" || seen.Risk != tools.RiskWrite || !strings.Contains(string(seen.Args), "x.txt") {
		t.Errorf("hook saw %+v", seen)
	}
	if !strings.Contains(bodies()[1], "blocked by policy") || result.Err == nil || audit[0].Decision != "blocked" {
		t.Errorf("model, event and audit must all show the block: event %+v, audit %+v", result, audit[0])
	}
}

func TestPostToolAddsToWhatTheModelSees(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{toolCallResp("c1", "read_file", `{"path":"none.txt"}`), finalResp("ok")})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	var seen ToolCall
	a.PostTool = func(_ context.Context, c ToolCall) string { seen = c; return "LINT-NOTE" }
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if seen.Err == nil || !strings.Contains(bodies()[1], "LINT-NOTE") {
		t.Errorf("hook saw %+v; model got %s", seen, bodies()[1])
	}
}

func TestHiddenToolIsExplainedNotFatal(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{toolCallResp("c1", "write_file", `{"path":"x","content":"d"}`), finalResp("plan")})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	a.Registry = a.Registry.ReadOnly()
	out, err := a.Run(context.Background(), "plan it")
	if err != nil || out != "plan" || !strings.Contains(bodies()[1], "read-only") {
		t.Errorf("out %q, err %v", out, err)
	}
	if strings.Contains(bodies()[0], `"write_file"`) {
		t.Error("the model was offered write_file")
	}
}

// delegating returns a parent agent that has the delegate_task tool.
func delegating(t *testing.T, url string) (*Agent, *tools.Workspace) {
	a, ws := newAgent(t, url)
	a.Registry.Register(NewDelegateTool(a))
	return a, ws
}

func TestDelegateRunsAFreshReadOnlySubagent(t *testing.T) {
	usage := func(resp string) string {
		return strings.TrimSuffix(resp, "}") + `,"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}`
	}
	srv, bodies := bodyCaptureServer(t, []string{
		usage(toolCallResp("p1", "delegate_task", `{"task":"SUB-TASK"}`)),
		usage(toolCallResp("s1", "list_dir", `{"path":"."}`)),
		usage(finalResp("SUB-ANSWER")),
		usage(finalResp("parent done")),
	})
	defer srv.Close()
	a, _ := delegating(t, srv.URL)
	var events []Event
	a.Emit = func(e Event) { events = append(events, e) }
	var audit []AuditEntry
	a.Audit = func(e AuditEntry) { audit = append(audit, e) }
	out, err := a.Run(context.Background(), "PARENT-TASK")
	if err != nil || out != "parent done" {
		t.Fatalf("out %q, err %v", out, err)
	}
	sub := bodies()[1]
	if !strings.Contains(sub, "SUB-TASK") || strings.Contains(sub, "PARENT-TASK") {
		t.Error("the subagent must start fresh with only its task")
	}
	for _, no := range []string{`"delegate_task"`, `"write_file"`, `"run_command"`} {
		if strings.Contains(sub, no) {
			t.Errorf("a read-only subagent was offered %s", no)
		}
	}
	if !strings.Contains(bodies()[3], "SUB-ANSWER") {
		t.Error("the answer did not reach the parent")
	}
	var started, done, labelled int
	for _, e := range events {
		switch {
		case e.Kind == EventStarted:
			started++
		case e.Kind == EventDone:
			done++
		case e.Kind == EventToken && e.Token == "SUB-ANSWER":
			t.Error("subagent text leaked into the parent's output")
		case e.Tool == "list_dir":
			if e.Agent == "" {
				t.Error("a subagent tool event has no Agent label")
			}
			labelled++
		}
	}
	if started != 1 || done != 1 || labelled != 2 {
		t.Errorf("started %d, done %d, subagent tool events %d; want 1, 1, 2", started, done, labelled)
	}
	if a.Metrics.TotalTokens != 44 {
		t.Errorf("total tokens = %d, want 44 with the subagent's", a.Metrics.TotalTokens)
	}
	metrics := 0
	for _, e := range audit {
		if e.Tool == "task_metrics" {
			metrics++
		}
		if e.Tool == "list_dir" && e.Agent == "" {
			t.Error("a subagent audit row has no agent label")
		}
	}
	if metrics != 1 {
		t.Errorf("%d task_metrics rows, want 1", metrics)
	}
}

func TestDelegateWriteStillAsksAndRunsHooks(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"write it","write":true}`),
		toolCallResp("s1", "write_file", `{"path":"x.txt","content":"d"}`),
		finalResp("sub done"), finalResp("done"),
	})
	defer srv.Close()
	a, ws := delegating(t, srv.URL)
	var asked, hooked []string
	a.Confirm = func(action, _ string) (bool, error) { asked = append(asked, action); return true, nil }
	a.PreTool = func(_ context.Context, c ToolCall) error { hooked = append(hooked, c.Tool); return nil }
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "write_file" || strings.Join(hooked, ",") != "delegate_task,write_file" {
		t.Errorf("asked %v, hooked %v", asked, hooked)
	}
	if _, err := os.Stat(filepath.Join(ws.Root, "x.txt")); err != nil {
		t.Error(err)
	}
}

func TestDelegateNeverHasMoreToolsThanItsParent(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"write it","write":true}`), finalResp("sub"), finalResp("done"),
	})
	defer srv.Close()
	a, _ := delegating(t, srv.URL)
	a.Registry = a.Registry.ReadOnly()
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bodies()[1], `"write_file"`) {
		t.Error("a read-only parent gave its subagent write_file")
	}
}

func TestDelegateReportsFailureHonestly(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"t"}`), toolCallResp("s1", "made_up", `{}`), toolCallResp("s2", "made_up", `{}`), toolCallResp("s3", "made_up", `{}`), finalResp("parent copes"),
	})
	defer srv.Close()
	a, _ := delegating(t, srv.URL)
	var failed bool
	a.Emit = func(e Event) {
		if e.Kind == EventError {
			t.Errorf("a subagent failure ended the parent's turn: %v", e.Err)
		}
		if e.Kind == EventToolResult && e.Tool == "delegate_task" {
			failed = e.Err != nil
		}
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !failed || !strings.Contains(bodies()[4], "unknown_tool") {
		t.Errorf("failed = %v; the parent got %s", failed, bodies()[4])
	}
	if _, err := NewDelegateTool(a).Execute(context.Background(), json.RawMessage(`{"task":"  "}`)); err == nil {
		t.Error("a blank task must be refused")
	}
}
