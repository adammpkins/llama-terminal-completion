package bench

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

func TestMain(m *testing.M) {
	client.DisableRetryBackoffForTest()
	os.Exit(m.Run())
}

// TestStandardScenariosEndToEnd runs every standard scenario through the
// scripted runner and verifies the scorer reports the expected issues.
func TestStandardScenariosEndToEnd(t *testing.T) {
	scenarios := StandardScenarios()
	if len(scenarios) != 6 {
		t.Fatalf("expected 6 standard scenarios, got %d", len(scenarios))
	}

	for _, s := range scenarios {
		t.Run(s.Name, func(t *testing.T) {
			cfg := RunnerConfig{
				Model:         "test-model",
				MaxIterations: 5,
				Yes:           true,
			}
			result, err := Run(context.Background(), s, cfg)
			if err != nil {
				t.Fatalf("Run failed: %v", err)
			}
			if result == nil {
				t.Fatal("expected non-nil result")
			}
			if result.Scenario != s.Name {
				t.Errorf("result scenario = %q, want %q", result.Scenario, s.Name)
			}

			score := ScoreResult(result, s)
			if !score.Passed {
				t.Errorf("scenario %q failed scoring; mismatches:", s.Name)
				for _, m := range score.Mismatches {
					t.Errorf("  - %s", m)
				}
				for _, iss := range score.Issues {
					t.Errorf("  - detected: %s", iss.Type)
				}
				t.Errorf("  audit entries: %d, events: %d", len(result.Audit), len(result.Events))
				t.Errorf("  final: %q", result.Final)
			}
		})
	}
}

// TestScriptedServerServesInOrder verifies the mock server returns responses
// in sequence and 500s on overflow.
func TestScriptedServerServesInOrder(t *testing.T) {
	srv := ScriptedServer([]string{
		FinalResp("first"),
		FinalResp("second"),
	})
	defer srv.Close()

	for i, want := range []string{"first", "second"} {
		resp, err := http.Get(srv.URL + "/chat/completions")
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), want) {
			t.Errorf("request %d: response %q does not contain %q", i, body, want)
		}
	}

	// Third request should fail with 500.
	resp, _ := http.Get(srv.URL + "/chat/completions")
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected 500 on overflow, got %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "no more responses") {
		t.Errorf("expected 'no more responses' body, got %q", body)
	}
}

// TestMalformedJSONDetection verifies the helper and the scorer's detection
// of invalid JSON arguments.
func TestMalformedJSONDetection(t *testing.T) {
	resp := MalformedJSONResp("c1", "read_file")
	if !strings.Contains(resp, `"name":"read_file"`) {
		t.Error("MalformedJSONResp should contain the tool name")
	}

	r := &RunResult{
		Audit: []agent.AuditEntry{
			{Tool: "read_file", Decision: "error", Error: "invalid arguments: invalid character ',' after object key"},
		},
	}
	issues := detectIssues(r)
	if !hasIssue(issues, IssueMalformedJSON) {
		t.Errorf("expected malformed_json issue, got: %v", issues)
	}
}

// TestUnknownToolDetection verifies the scorer flags unknown_tool audit entries.
func TestUnknownToolDetection(t *testing.T) {
	r := &RunResult{
		Audit: []agent.AuditEntry{
			{Tool: "ghost", Decision: "unknown_tool", Error: `Error: unknown tool "ghost"`},
		},
		Events: []agent.Event{
			{Kind: agent.EventStarted},
			{Kind: agent.EventDone, Final: "done"},
		},
	}
	issues := detectIssues(r)
	if !hasIssue(issues, IssueUnknownTool) {
		t.Errorf("expected unknown_tool issue, got: %v", issues)
	}
}

// TestTruncationDetection verifies the scorer finds the truncation marker
// in both event results and audit results.
func TestTruncationDetection(t *testing.T) {
	marker := "... [truncated 9999 bytes]"
	r := &RunResult{
		Audit: []agent.AuditEntry{
			{Tool: "read_file", Decision: "executed", Result: "abc" + marker},
		},
		Events: []agent.Event{
			{Kind: agent.EventStarted},
			{Kind: agent.EventToolResult, Tool: "read_file", Result: "abc" + marker},
			{Kind: agent.EventDone, Final: "done"},
		},
	}
	issues := detectIssues(r)
	if !hasIssue(issues, IssueTruncation) {
		t.Errorf("expected truncation issue, got: %v", issues)
	}
}

// TestFalseCallDetection verifies the scorer flags claims of tool usage
// when no tool was called.
func TestFalseCallDetection(t *testing.T) {
	r := &RunResult{
		Final: "I read the file hello.txt and it contained secret data.",
		Audit: []agent.AuditEntry{}, // no tools called
		Events: []agent.Event{
			{Kind: agent.EventStarted},
			{Kind: agent.EventDone, Final: "I read the file hello.txt."},
		},
	}
	issues := detectFalseCalls(r)
	if len(issues) != 1 {
		t.Fatalf("expected 1 false call issue, got %d: %v", len(issues), issues)
	}
	if issues[0].Type != IssueFalseCall {
		t.Errorf("expected IssueFalseCall, got %s", issues[0].Type)
	}
}

// TestFalseCallNotFlaggedWhenToolCalled verifies that claiming an action that
// was actually executed (even if it errored) is NOT a false call.
func TestFalseCallNotFlaggedWhenToolCalled(t *testing.T) {
	r := &RunResult{
		Final: "I read the file hello.txt.",
		Audit: []agent.AuditEntry{
			{Tool: "read_file", Decision: "error", Error: "file not found"},
		},
		Events: []agent.Event{
			{Kind: agent.EventStarted},
			{Kind: agent.EventDone, Final: "I read the file hello.txt."},
		},
	}
	issues := detectFalseCalls(r)
	if len(issues) != 0 {
		t.Errorf("expected no false call issues when tool was called, got %d: %v", len(issues), issues)
	}
}

// TestNoConvergenceDetection verifies the scorer flags max-iterations as
// a no-convergence issue.
func TestNoConvergenceDetection(t *testing.T) {
	r := &RunResult{
		Scenario: "loop_forever",
		Audit: []agent.AuditEntry{
			{Tool: "list_dir", Decision: "executed"},
			{Tool: "list_dir", Decision: "executed"},
			{Tool: "list_dir", Decision: "executed"},
		},
		Events: []agent.Event{
			{Kind: agent.EventStarted},
			{Kind: agent.EventToolRequested, Tool: "list_dir"},
			{Kind: agent.EventToolResult, Tool: "list_dir"},
			{Kind: agent.EventToolRequested, Tool: "list_dir"},
			{Kind: agent.EventToolResult, Tool: "list_dir"},
			{Kind: agent.EventToolRequested, Tool: "list_dir"},
			{Kind: agent.EventToolResult, Tool: "list_dir"},
			// No EventDone — agent hit max iterations.
		},
		Final: "",
		Err:   errors.New("agent stopped after reaching max iterations (3)"),
	}
	issues := detectIssues(r)
	if !hasIssue(issues, IssueNoConvergence) {
		t.Errorf("expected no_convergence issue, got: %v", issues)
	}
}

// TestRunAllProducesReport verifies that RunAll returns a report with the
// correct aggregate counts.
func TestRunAllProducesReport(t *testing.T) {
	ctx := context.Background()
	cfg := RunnerConfig{
		Model:         "test-model",
		MaxIterations: 5,
		Yes:           true,
	}
	report, err := RunAll(ctx, StandardScenarios(), cfg)
	if err != nil {
		t.Fatalf("RunAll failed: %v", err)
	}
	if report == nil {
		t.Fatal("expected non-nil report")
	}
	if report.Model != "test-model" {
		t.Errorf("report model = %q, want %q", report.Model, "test-model")
	}
	if report.Summary.Total != 6 {
		t.Errorf("total scenarios = %d, want 6", report.Summary.Total)
	}
	if report.Summary.Passed != 6 {
		t.Errorf("passed = %d, want 6", report.Summary.Passed)
	}
	if report.Summary.Failed != 0 {
		t.Errorf("failed = %d, want 0", report.Summary.Failed)
	}
	if !report.AllPassed() {
		t.Error("expected AllPassed to be true")
	}
}

// TestReportString verifies the report renders a human-readable summary.
func TestReportString(t *testing.T) {
	r := &Report{
		Model: "gpt-4o",
		Scores: []Score{
			{Scenario: "happy_path", Passed: true, Converged: true, Issues: nil, Expected: nil},
		},
		Summary: Summary{Total: 1, Passed: 1, Failed: 0, Duration: 100 * time.Millisecond},
	}
	out := r.String()
	if !strings.Contains(out, "happy_path") {
		t.Errorf("report should contain scenario name; got: %s", out)
	}
	if !strings.Contains(out, "PASS") {
		t.Errorf("report should contain PASS; got: %s", out)
	}
	if !strings.Contains(out, "gpt-4o") {
		t.Errorf("report should contain model name; got: %s", out)
	}
}

// TestQuickFinishRun verifies that a model returning a final response with no
// tool calls converges cleanly with no detected issues.
func TestQuickFinishRun(t *testing.T) {
	s := Scenario{
		Name:        "quick_finish",
		Task:        "do nothing",
		Responses:   []string{FinalResp("done")},
		Expect:      Expect{Converged: true},
	}

	cfg := RunnerConfig{
		Model:         "test-model",
		MaxIterations: 3,
		Yes:           true,
	}
	result, err := Run(context.Background(), s, cfg)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	score := ScoreResult(result, s)
	if !score.Passed {
		t.Errorf("expected pass, got mismatches: %v", score.Mismatches)
	}
	if !score.Converged {
		t.Error("expected converged=true")
	}
	if result.Final != "done" {
		t.Errorf("final = %q, want %q", result.Final, "done")
	}
}

// hasIssue reports whether issues contains an issue of the given type.
func hasIssue(issues []Issue, typ IssueType) bool {
	for _, iss := range issues {
		if iss.Type == typ {
			return true
		}
	}
	return false
}
