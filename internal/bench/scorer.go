package bench

import (
	"fmt"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
)

// Score is the outcome of scoring a scenario run.
type Score struct {
	Scenario   string
	Passed     bool
	Converged  bool
	Issues     []Issue
	Expected   []IssueType
	Mismatches []string
}

// ScoreResult evaluates a run result against its scenario's expectations,
// detecting reliability issues from the captured audit entries and event stream.
func ScoreResult(r *RunResult, s Scenario) Score {
	score := Score{
		Scenario: s.Name,
		Expected: s.Expect.Issues,
	}

	issues := detectIssues(r)
	score.Issues = issues

	// Determine convergence from the event stream.
	score.Converged = false
	for _, e := range r.Events {
		if e.Kind == agent.EventDone {
			score.Converged = true
			break
		}
	}

	// Compare detected issues against expectations.
	detected := make(map[IssueType]bool, len(issues))
	for _, iss := range issues {
		detected[iss.Type] = true
	}
	expected := make(map[IssueType]bool, len(s.Expect.Issues))
	for _, it := range s.Expect.Issues {
		expected[it] = true
	}

	passed := true
	if score.Converged != s.Expect.Converged {
		passed = false
		score.Mismatches = append(score.Mismatches,
			fmt.Sprintf("convergence: expected %v, got %v", s.Expect.Converged, score.Converged))
	}
	for it := range expected {
		if !detected[it] {
			passed = false
			score.Mismatches = append(score.Mismatches,
				fmt.Sprintf("expected issue %q not detected", it))
		}
	}
	for it := range detected {
		if !expected[it] {
			passed = false
			score.Mismatches = append(score.Mismatches,
				fmt.Sprintf("unexpected issue %q detected", it))
		}
	}
	score.Passed = passed
	return score
}

// detectIssues scans audit entries and events for known reliability issue types.
func detectIssues(r *RunResult) []Issue {
	var issues []Issue

	// --- No convergence: agent didn't reach EventDone. ---
	converged := false
	for _, e := range r.Events {
		if e.Kind == agent.EventDone {
			converged = true
			break
		}
	}
	if !converged {
		detail := "agent did not reach a final response"
		if r.Err != nil {
			detail = r.Err.Error()
		}
		issues = append(issues, Issue{
			Type:   IssueNoConvergence,
			Detail: detail,
		})
	}

	// --- Malformed JSON: tool execution failed due to unparseable arguments. ---
	for _, a := range r.Audit {
		if a.Decision == "error" && isMalformedJSONError(a.Error) {
			issues = append(issues, Issue{
				Type:   IssueMalformedJSON,
				Detail: fmt.Sprintf("tool %q: %s", a.Tool, a.Error),
			})
		}
	}

	// --- Unknown tool: registry lookup failed. ---
	for _, a := range r.Audit {
		if a.Decision == "unknown_tool" {
			issues = append(issues, Issue{
				Type:   IssueUnknownTool,
				Detail: fmt.Sprintf("tool %q not in registry", a.Tool),
			})
		}
	}

	// --- Truncation: tool result contains the workspace truncation marker. ---
	const truncationMarker = "... [truncated"
	truncatedTools := make(map[string]bool)
	for _, e := range r.Events {
		if e.Kind == agent.EventToolResult && strings.Contains(e.Result, truncationMarker) {
			truncatedTools[e.Tool] = true
		}
	}
	for _, a := range r.Audit {
		if strings.Contains(a.Result, truncationMarker) {
			truncatedTools[a.Tool] = true
		}
	}
	for tool := range truncatedTools {
		issues = append(issues, Issue{
			Type:   IssueTruncation,
			Detail: fmt.Sprintf("tool %q output truncated", tool),
		})
	}

	// --- False call: final response claims an action no tool was called for. ---
	issues = append(issues, detectFalseCalls(r)...)

	return issues
}

// isMalformedJSONError returns true if the error string suggests invalid JSON
// arguments rather than an execution or I/O error.
func isMalformedJSONError(msg string) bool {
	// The tools package wraps parse failures as "invalid arguments: ...".
	// The Go JSON decoder produces messages containing "invalid character",
	// "cannot unmarshal", or "unexpected end of".
	return strings.Contains(msg, "invalid arguments") ||
		strings.Contains(msg, "invalid character") ||
		strings.Contains(msg, "cannot unmarshal") ||
		strings.Contains(msg, "unexpected end of")
}

// falseCallPatterns maps a tool name to substrings of a final response that
// claim the tool was used. If the tool was never called (absent from the audit
// trail), the claim is a false call.
var falseCallPatterns = map[string][]string{
	"read_file":  {"i read", "read the file", "reading the file"},
	"write_file": {"i wrote", "i created", "created the file", "wrote the file"},
	"list_dir":   {"i listed", "listed the directory"},
	"grep":       {"i searched", "grep found"},
	"edit_file":  {"i edited", "i modified", "modified the file"},
}

// detectFalseCalls checks whether the model's final response claims actions
// that were never backed by actual tool calls in the audit trail.
func detectFalseCalls(r *RunResult) []Issue {
	var issues []Issue
	if r.Final == "" {
		return issues
	}
	lower := strings.ToLower(r.Final)

	calledTools := make(map[string]bool, len(r.Audit))
	for _, a := range r.Audit {
		calledTools[a.Tool] = true
	}

	for tool, patterns := range falseCallPatterns {
		if calledTools[tool] {
			continue // tool was invoked (regardless of outcome) — not a false claim
		}
		for _, p := range patterns {
			if strings.Contains(lower, p) {
				issues = append(issues, Issue{
					Type:   IssueFalseCall,
					Detail: fmt.Sprintf("final response claims %q but tool %q was never called", p, tool),
				})
				break
			}
		}
	}
	return issues
}
