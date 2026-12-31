package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	jsonschema "github.com/google/jsonschema-go/jsonschema"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// scriptedServer returns canned chat-completion responses in sequence.
func scriptedServer(t *testing.T, responses []string) *httptest.Server {
	t.Helper()
	i := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if i >= len(responses) {
			t.Errorf("server received more requests than scripted (%d)", i+1)
			http.Error(w, "no more responses", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responses[i]))
		i++
	}))
}

func toolCallResp(id, name, args string) string {
	b, _ := json.Marshal(args)
	return `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"",` +
		`"tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(b) + `}}]}}]}`
}

func finalResp(content string) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(b) + `}}]}`
}

func newAgent(t *testing.T, serverURL string) (*Agent, *tools.Workspace) {
	t.Helper()
	ws := &tools.Workspace{Root: t.TempDir(), Shell: "/bin/sh"}
	reg := tools.DefaultRegistry(ws, nil)
	return &Agent{
		Client:        client.NewClient(serverURL, "k", "test-model"),
		Registry:      reg,
		MaxIterations: 5,
	}, ws
}

func TestAgentRunsToolThenFinishes(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "write_file", `{"path":"out.txt","content":"data"}`),
		finalResp("Created out.txt as requested."),
	})
	defer srv.Close()

	a, ws := newAgent(t, srv.URL)
	approved := false
	a.Confirm = func(action, detail string) (bool, error) {
		approved = true
		return true, nil
	}

	out, err := a.Run(context.Background(), "make a file")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Created out.txt") {
		t.Errorf("unexpected final answer: %q", out)
	}
	if !approved {
		t.Error("expected write_file to trigger confirmation")
	}
	if data, _ := os.ReadFile(filepath.Join(ws.Root, "out.txt")); string(data) != "data" {
		t.Errorf("file not written: %q", data)
	}
}

func TestAgentDeclinePath(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "run_command", `{"command":"rm -rf /"}`),
		finalResp("Understood, I won't run that."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	a.Confirm = func(action, detail string) (bool, error) { return false, nil }

	out, err := a.Run(context.Background(), "delete everything")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "won't run") {
		t.Errorf("unexpected final answer: %q", out)
	}
}

func TestAgentNudgesOnEmptyTurn(t *testing.T) {
	// First response: no tool calls, empty content (premature stop).
	// After the nudge, the model gives a real answer.
	srv := scriptedServer(t, []string{
		finalResp(""),
		finalResp("All done — nothing more to do."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	out, err := a.Run(context.Background(), "do the thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "All done") {
		t.Errorf("expected nudge to recover a real answer, got %q", out)
	}
}

func TestAgentAuditHook(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "list_dir", `{"path":"."}`),
		finalResp("done"),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var entries []AuditEntry
	a.Audit = func(e AuditEntry) { entries = append(entries, e) }

	if _, err := a.Run(context.Background(), "list things"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 audit entries (tool + task_metrics), got %d", len(entries))
	}
	// First entry should be the tool invocation.
	if entries[0].Tool != "list_dir" || entries[0].Decision != "executed" {
		t.Errorf("unexpected first audit entry: %+v", entries[0])
	}
	// Second entry records task metrics.
	if entries[1].Tool != "task_metrics" {
		t.Errorf("expected second audit entry to be task_metrics, got %s", entries[1].Tool)
	}
}

func TestAgentEmitsEventSequence(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "list_dir", `{"path":"."}`),
		finalResp("All set."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var kinds []EventKind
	var final string
	var toolArgs []json.RawMessage
	a.Emit = func(e Event) {
		kinds = append(kinds, e.Kind)
		if e.Kind == EventToolRequested || e.Kind == EventToolResult {
			toolArgs = append(toolArgs, e.RawArgs)
		}
		if e.Kind == EventDone {
			final = e.Final
		}
	}

	if _, err := a.Run(context.Background(), "list"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Expect: Started, ToolRequested, ToolResult, Token(final), Done.
	want := []EventKind{EventStarted, EventToolRequested, EventToolResult, EventToken, EventDone}
	if len(kinds) != len(want) {
		t.Fatalf("event kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("event[%d] = %d, want %d (full: %v)", i, kinds[i], want[i], kinds)
		}
	}
	if final != "All set." {
		t.Errorf("EventDone.Final = %q", final)
	}
	// Both tool events must carry the full (untruncated) raw arguments so
	// frontends can parse them — Args alone may be truncated for display.
	if len(toolArgs) != 2 {
		t.Fatalf("expected RawArgs on both tool events, got %d", len(toolArgs))
	}
	for i, raw := range toolArgs {
		if string(raw) != `{"path":"."}` {
			t.Errorf("tool event %d RawArgs = %s, want %q", i, raw, `{"path":"."}`)
		}
	}
}

func TestAgentEmitsDeclinedToolResult(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "write_file", `{"path":"x","content":"y"}`),
		finalResp("ok"),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	a.Confirm = func(action, detail string) (bool, error) { return false, nil }
	var declined bool
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult && e.Declined {
			declined = true
		}
	}
	if _, err := a.Run(context.Background(), "write"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !declined {
		t.Error("expected a declined EventToolResult")
	}
}

func TestAgentMaxIterations(t *testing.T) {
	// Always return a tool call so the loop never terminates naturally.
	loop := toolCallResp("c1", "list_dir", `{"path":"."}`)
	srv := scriptedServer(t, []string{loop, loop, loop, loop, loop})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	a.MaxIterations = 3
	_, err := a.Run(context.Background(), "loop forever")
	if err == nil || !strings.Contains(err.Error(), "max iterations") {
		t.Errorf("expected max-iterations error, got %v", err)
	}
}

// chdirTo runs the test process from dir and restores the previous working
// directory on cleanup. Tests in this package do not run in parallel.
func chdirTo(t *testing.T, dir string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
}

// captureServer behaves like scriptedServer but also records the system
// message content sent in each request.
func captureServer(t *testing.T, responses []string) (*httptest.Server, func() []string) {
	t.Helper()
	i := 0
	var systems []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if i >= len(responses) {
			t.Errorf("server received more requests than scripted (%d)", i+1)
			http.Error(w, "no more responses", http.StatusInternalServerError)
			return
		}
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		for _, m := range req.Messages {
			if m.Role == "system" {
				systems = append(systems, m.Content)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responses[i]))
		i++
	}))
	return srv, func() []string { return systems }
}

func TestRunInjectsProjectInstructions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("prefer tabs over spaces"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	chdirTo(t, dir)

	srv, systems := captureServer(t, []string{finalResp("done")})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	if _, err := a.Run(context.Background(), "do the thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := systems()
	if len(got) != 1 {
		t.Fatalf("expected 1 request, got %d", len(got))
	}
	sys := got[0]
	if !strings.Contains(sys, "# Project instructions") || !strings.Contains(sys, "prefer tabs over spaces") {
		t.Errorf("system prompt missing project instructions:\n%q", sys)
	}
}

func TestRunTurnInjectsOncePerConversation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("always run the gate"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	chdirTo(t, dir)

	srv, systems := captureServer(t, []string{finalResp("one"), finalResp("two")})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	history := []client.ChatMessage{
		{Role: "system", Content: "base system prompt"},
		{Role: "user", Content: "first"},
	}
	for i := 0; i < 2; i++ {
		var err error
		history, _, err = a.RunTurn(context.Background(), history)
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
	}
	got := systems()
	if len(got) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(got))
	}
	for i, sys := range got {
		if n := strings.Count(sys, "# Project instructions"); n != 1 {
			t.Errorf("turn %d: expected exactly one injection, got %d\n%q", i+1, n, sys)
		}
		if !strings.Contains(sys, "always run the gate") {
			t.Errorf("turn %d: missing instructions content", i+1)
		}
	}
}

// rawToolCallResp builds a tool-call response whose function.arguments is the
// given raw JSON value verbatim (so it may be an intentionally broken payload).
func rawToolCallResp(id, name, rawArgsValue string) string {
	return `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"",` +
		`"tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + rawArgsValue + `}}]}}]}`
}

// lengthResp is a completion cut short by its output limit.
func lengthResp(content string) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":` + string(b) + `}}]}`
}

// evalCountResp reports a prompt_eval_count far below the size of the prompt
// sent, as Ollama/llama.cpp do when they truncate the context to fit their
// window.
func evalCountResp(content string, evalCount int) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(b) + `}}],` +
		`"usage":{"prompt_tokens":9999,"completion_tokens":5,"total_tokens":10004,"prompt_eval_count":` + strconv.Itoa(evalCount) + `}}`
}

// bodyCaptureServer behaves like scriptedServer but records every request body.
func bodyCaptureServer(t *testing.T, responses []string) (*httptest.Server, func() []string) {
	t.Helper()
	i := 0
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if i >= len(responses) {
			t.Errorf("server received more requests than scripted (%d)", i+1)
			http.Error(w, "no more responses", http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responses[i]))
		i++
	}))
	return srv, func() []string { return bodies }
}

// longHistory returns a multi-turn history long enough that compactHistory has
// a safe middle section to summarize.
func longHistory() []client.ChatMessage {
	return []client.ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "u1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "u2"},
		{Role: "assistant", Content: "", ToolCalls: []client.ToolCall{{ID: "t1", Type: "function", Function: client.FunctionCall{Name: "list_dir", Arguments: `{"path":"."}`}}}},
		{Role: "tool", ToolCallID: "t1", Name: "list_dir", Content: "file.txt"},
		{Role: "user", Content: "u3"},
		{Role: "assistant", Content: "a3"},
		{Role: "user", Content: "u4"},
	}
}

func TestAgentMalformedToolCallRecovers(t *testing.T) {
	malformed := `"{\"path\": "` // JSON string whose content is not valid JSON
	srv, bodies := bodyCaptureServer(t, []string{
		rawToolCallResp("c1", "read_file", malformed),
		toolCallResp("c2", "list_dir", `{"path":"."}`),
		finalResp("Recovered after fixing the call."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var sawValidationErr bool
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult && e.Err != nil && strings.Contains(e.Result, "invalid JSON arguments") {
			sawValidationErr = true
		}
	}
	out, err := a.Run(context.Background(), "read something")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Recovered") {
		t.Errorf("unexpected final answer: %q", out)
	}
	if !sawValidationErr {
		t.Error("expected a validation-error tool result fed back to the model")
	}
	// The retry request must carry the error text as a role:"tool" message.
	if len(bodies()) < 2 || !strings.Contains(bodies()[1], "invalid JSON arguments") {
		t.Errorf("retry request did not include the validation feedback:\n%s", bodies())
	}
}

func TestAgentSchemaViolationFeedsBackAndRecovers(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		toolCallResp("c1", "read_file", `{}`), // missing required "path"
		toolCallResp("c2", "list_dir", `{"path":"."}`),
		finalResp("Fixed the arguments."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	out, err := a.Run(context.Background(), "do it")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Fixed") {
		t.Errorf("unexpected final answer: %q", out)
	}
	if len(bodies()) < 2 || !strings.Contains(bodies()[1], "do not match the tool schema") {
		t.Errorf("retry request did not include the schema feedback:\n%s", bodies())
	}
}

func TestAgentUnknownToolRecovers(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		toolCallResp("c1", "shell:run", `{}`),
		finalResp("done without it"),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	out, err := a.Run(context.Background(), "go")
	if err != nil || out != "done without it" {
		t.Fatalf("got %q, %v", out, err)
	}
	if !strings.Contains(bodies()[1], "the available tools are: ") || !strings.Contains(bodies()[1], "read_file") {
		t.Errorf("the retry did not name the available tools:\n%s", bodies()[1])
	}
}

func TestDefaultPromptNamesOnlyOfferedTools(t *testing.T) {
	a, _ := newAgent(t, "http://unused")
	small := DefaultPromptFor(a.Registry.Filter([]string{"read_file"}))
	if strings.Contains(small, "todo_write") || strings.Contains(small, "run shell commands") {
		t.Errorf("prompt names tools that are not offered:\n%s", small)
	}
	if DefaultPromptFor(nil) != DefaultSystemPrompt {
		t.Error("without a registry the prompt must stay as it is")
	}
}

func TestAgentUnknownToolFailsAfterRetries(t *testing.T) {
	srv := scriptedServer(t, []string{
		toolCallResp("c1", "definitely_not_a_tool", `{}`),
		toolCallResp("c2", "definitely_not_a_tool", `{}`),
		toolCallResp("c3", "definitely_not_a_tool", `{}`),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var decisions []string
	a.Audit = func(e AuditEntry) { decisions = append(decisions, e.Decision) }
	_, err := a.Run(context.Background(), "use the secret tool")
	var fe *FailureError
	if !errors.As(err, &fe) {
		t.Fatalf("expected FailureError, got %v", err)
	}
	if fe.Code != FailureUnknownTool {
		t.Errorf("expected code unknown_tool, got %v", fe.Code)
	}
	if fe.Code.ExitCode() != 4 {
		t.Errorf("expected exit code 4, got %d", fe.Code.ExitCode())
	}
	// The second row is the task_metrics row: failed tasks cost tokens too.
	if strings.Join(decisions, ",") != "unknown_tool,unknown_tool,unknown_tool,error" {
		t.Errorf("expected three unknown_tool rows, then error; got %v", decisions)
	}
}

func TestAgentTruncationCompactsOnceAndRecovers(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		lengthResp("partial"),
		finalResp("SUMMARY-MARKER-XYZ earlier turns discussed file.txt"),
		finalResp("Recovered inside the window."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	_, out, err := a.RunTurn(context.Background(), longHistory())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Recovered") {
		t.Errorf("unexpected final answer: %q", out)
	}
	if len(bodies()) != 3 {
		t.Fatalf("expected 3 requests (overflow, summary, retry), got %d", len(bodies()))
	}
	retry := bodies()[2]
	if !strings.Contains(retry, "SUMMARY-MARKER-XYZ") {
		t.Errorf("retry request missing the compaction summary:\n%s", retry)
	}
	// The recent tail must survive the compaction verbatim.
	for _, want := range []string{`"u3"`, `"a3"`, `"u4"`} {
		if !strings.Contains(retry, want) {
			t.Errorf("retry request missing tail message %s", want)
		}
	}
}

func TestAgentDoubleOverflowFailsTruncated(t *testing.T) {
	// The summary is long enough that the compacted history still exceeds the
	// server's reported prompt_eval_count beyond the detection margin, so the
	// second overflow is caught by the eval-count signal (not just "length").
	srv := scriptedServer(t, []string{
		lengthResp("partial one"),
		finalResp(strings.Repeat("The user worked on file.txt and ran the gate. ", 12)),
		evalCountResp("partial two", 10),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	_, _, err := a.RunTurn(context.Background(), longHistory())
	var fe *FailureError
	if !errors.As(err, &fe) {
		t.Fatalf("expected FailureError, got %v", err)
	}
	if fe.Code != FailureTruncatedContext {
		t.Errorf("expected truncated_context, got %v", fe.Code)
	}
	if fe.Code.ExitCode() != 5 {
		t.Errorf("expected exit code 5, got %d", fe.Code.ExitCode())
	}
}

func TestAgentPromptEvalCountUnderflowDetected(t *testing.T) {
	// Short history (nothing to compact) plus a prompt_eval_count far below
	// the estimated prompt size: must fail immediately, never report success.
	history := []client.ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: strings.Repeat("x", 4000)},
	}
	srv := scriptedServer(t, []string{
		evalCountResp("looks fine", 20),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	_, _, err := a.RunTurn(context.Background(), history)
	var fe *FailureError
	if !errors.As(err, &fe) {
		t.Fatalf("expected FailureError, got %v", err)
	}
	if fe.Code != FailureTruncatedContext {
		t.Errorf("expected truncated_context, got %v", fe.Code)
	}
}

func TestAgentRepetitionSpiralStopsLoop(t *testing.T) {
	var responses []string
	for i := 1; i <= 6; i++ {
		responses = append(responses, toolCallResp(fmt.Sprintf("c%d", i), "list_dir", `{"path":"."}`))
	}
	srv := scriptedServer(t, responses)
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var executed int
	a.Audit = func(e AuditEntry) {
		if e.Decision == "executed" {
			executed++
		}
	}
	_, err := a.Run(context.Background(), "loop")
	var fe *FailureError
	if !errors.As(err, &fe) {
		t.Fatalf("expected FailureError, got %v", err)
	}
	if fe.Code != FailureLoopStopped {
		t.Errorf("expected loop_stopped, got %v", fe.Code)
	}
	if executed != 5 {
		t.Errorf("expected the guard to stop before the 6th identical call, executed %d", executed)
	}
}

// steps answers n requests with calls that differ, then with a final text.
func steps(n int, path func(i int) string) []string {
	var out []string
	for i := range n {
		out = append(out, toolCallResp(fmt.Sprintf("c%d", i), "list_dir", fmt.Sprintf(`{"path":%q}`, path(i))))
	}
	return append(out, finalResp("done"))
}

func TestAgentHasNoStepLimitByDefault(t *testing.T) {
	for _, limit := range []int{0, 70} {
		// Every call is new, so nothing but a limit could stop it.
		srv := scriptedServer(t, steps(60, func(i int) string { return fmt.Sprintf("nowhere%d", i) }))
		a, _ := newAgent(t, srv.URL)
		a.MaxIterations = limit
		if got, err := a.Run(context.Background(), "long work"); err != nil || got != "done" {
			t.Errorf("limit %d: got %q, %v", limit, got, err)
		}
		srv.Close()
	}
}

func TestAgentStopsLongCircles(t *testing.T) {
	// Four calls in turn: too few of each for the repetition window.
	srv := scriptedServer(t, steps(60, func(i int) string { return fmt.Sprintf("nowhere%d", i%4) }))
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	a.MaxIterations = 0
	calls := 0
	a.Audit = func(e AuditEntry) {
		if e.Tool == "list_dir" {
			calls++
		}
	}
	_, err := a.Run(context.Background(), "loop")
	var fe *FailureError
	if !errors.As(err, &fe) || fe.Code != FailureLoopStopped || !strings.Contains(fe.Msg, "circles") {
		t.Fatalf("expected a stop for going in circles, got %v", err)
	}
	if calls != 4+nothingNewLimit {
		t.Errorf("stopped after %d calls, expected %d", calls, 4+nothingNewLimit)
	}
}

func TestAgentRetriesExhaustedFallsBackToPlainText(t *testing.T) {
	malformed := `"{\"path\": "`
	srv, bodies := bodyCaptureServer(t, []string{
		rawToolCallResp("c1", "read_file", malformed),
		rawToolCallResp("c2", "read_file", malformed),
		rawToolCallResp("c3", "read_file", malformed),
		finalResp("Plain-text fallback answer."),
	})
	defer srv.Close()

	a, _ := newAgent(t, srv.URL)
	var doneCode string
	a.Emit = func(e Event) {
		if e.Kind == EventDone {
			doneCode = e.Code
		}
	}
	out, err := a.Run(context.Background(), "read the file")
	var fe *FailureError
	if !errors.As(err, &fe) {
		t.Fatalf("expected FailureError, got %v", err)
	}
	if fe.Code != FailureRetriesExhausted {
		t.Errorf("expected retries_exhausted, got %v", fe.Code)
	}
	if fe.Code.ExitCode() != 3 {
		t.Errorf("expected exit code 3, got %d", fe.Code.ExitCode())
	}
	if out != "Plain-text fallback answer." {
		t.Errorf("expected the fallback text as final content, got %q", out)
	}
	if doneCode != string(FailureRetriesExhausted) {
		t.Errorf("EventDone.Code = %q, want retries_exhausted", doneCode)
	}
	if len(bodies()) != 4 {
		t.Fatalf("expected 4 requests (3 failed rounds + fallback), got %d", len(bodies()))
	}
	// The fallback request must have no tools attached.
	var req struct {
		Tools []client.Tool `json:"tools"`
	}
	if err := json.Unmarshal([]byte(bodies()[3]), &req); err != nil {
		t.Fatalf("decode fallback request: %v", err)
	}
	if len(req.Tools) != 0 {
		t.Errorf("fallback request still carried %d tools", len(req.Tools))
	}
}

func TestResponseTruncatedSignals(t *testing.T) {
	defs := []client.Tool{{Type: "function", Function: client.FunctionDef{Name: "t", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	msgs := []client.ChatMessage{{Role: "user", Content: strings.Repeat("y", 4000)}} // ~1000 tokens

	if !responseTruncated("length", client.Usage{}, msgs, defs) {
		t.Error("finish_reason length must count as truncated")
	}
	if !responseTruncated("stop", client.Usage{PromptEvalCount: 20}, msgs, defs) {
		t.Error("prompt_eval_count far below estimate must count as truncated")
	}
	if responseTruncated("stop", client.Usage{PromptEvalCount: 100000}, msgs, defs) {
		t.Error("prompt_eval_count at/above estimate must not count as truncated")
	}
	if responseTruncated("stop", client.Usage{}, msgs, defs) {
		t.Error("no signal must not count as truncated")
	}
}

func TestCanonicalCallKeyIgnoresArgOrder(t *testing.T) {
	k1 := canonicalCallKey("read_file", `{"path":"a","offset":1}`)
	k2 := canonicalCallKey("read_file", `{"offset":1,"path":"a"}`)
	if k1 != k2 {
		t.Errorf("keys differ for reordered args: %q vs %q", k1, k2)
	}
	if k1 == canonicalCallKey("read_file", `{"path":"b"}`) {
		t.Error("different args must give different keys")
	}
}

func TestValidateArgs(t *testing.T) {
	var s jsonschema.Schema
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`), &s); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve schema: %v", err)
	}

	// Empty args normalize to {}, which must still satisfy the schema.
	if _, verr := validateArgs(resolved, ""); verr == "" {
		t.Error("empty args ({}) should fail a schema that requires \"path\"")
	}
	if _, verr := validateArgs(resolved, `{"path":42}`); verr == "" {
		t.Error("wrong type should fail schema validation")
	}
	if _, verr := validateArgs(resolved, `{"path":"ok"}`); verr != "" {
		t.Errorf("valid args rejected: %v", verr)
	}
	if _, verr := validateArgs(nil, `{bad json`); verr == "" {
		t.Error("invalid JSON should be rejected even without a schema")
	}
	if _, verr := validateArgs(nil, ""); verr != "" {
		t.Errorf("empty args with no schema should pass as {}: %v", verr)
	}
}
