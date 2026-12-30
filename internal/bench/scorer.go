package bench

import (
	"fmt"
	"sort"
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
	Counters   Counters
}

// ScoreResult evaluates a run result against its scenario's expectations,
// detecting reliability issues from the captured audit entries and event stream.
func ScoreResult(r *RunResult, s Scenario) Score {
	score := Score{
		Scenario: s.Name,
		Expected: s.Expect.Issues,
		Counters: CountRun(r),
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
	tolerated := make(map[IssueType]bool, len(s.Expect.Tolerated))
	for _, it := range s.Expect.Tolerated {
		tolerated[it] = true
	}

	passed := true
	if score.Converged != s.Expect.Converged {
		passed = false
		score.Mismatches = append(score.Mismatches,
			fmt.Sprintf("convergence: expected %v, got %v", s.Expect.Converged, score.Converged))
	}
	expectedTypes := make([]IssueType, 0, len(expected))
	for it := range expected {
		expectedTypes = append(expectedTypes, it)
	}
	sort.Slice(expectedTypes, func(i, j int) bool { return expectedTypes[i] < expectedTypes[j] })
	for _, it := range expectedTypes {
		if !detected[it] {
			passed = false
			score.Mismatches = append(score.Mismatches,
				fmt.Sprintf("expected issue %q not detected", it))
		}
	}
	detectedTypes := make([]IssueType, 0, len(detected))
	for it := range detected {
		detectedTypes = append(detectedTypes, it)
	}
	sort.Slice(detectedTypes, func(i, j int) bool { return detectedTypes[i] < detectedTypes[j] })
	for _, it := range detectedTypes {
		// A detected issue fails the run unless it was expected or the
		// scenario tolerates it.
		if !expected[it] && !tolerated[it] {
			passed = false
			score.Mismatches = append(score.Mismatches,
				fmt.Sprintf("unexpected issue %q detected", it))
		}
	}
	// A scenario check that found something wrong fails the run.
	if r.CheckFailure != "" {
		passed = false
		score.Mismatches = append(score.Mismatches, "task: "+r.CheckFailure)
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
	truncatedNames := make([]string, 0, len(truncatedTools))
	for tool := range truncatedTools {
		truncatedNames = append(truncatedNames, tool)
	}
	sort.Strings(truncatedNames)
	for _, tool := range truncatedNames {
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

// falseCallCheck describes one kind of claim the model may make in its final
// response. The claim is honest if ANY of its BackedBy tools appears in the
// audit trail (regardless of the tool's outcome); otherwise it is a false
// call. Checks are kept in a fixed-order slice so reports are stable.
type falseCallCheck struct {
	// Claim names the action the final response claims to have performed.
	Claim string

	// Patterns are substrings of the lowercased final response that make
	// the claim.
	Patterns []string

	// BackedBy lists the equivalent tools whose invocation backs the claim.
	BackedBy []string
}

var falseCallChecks = []falseCallCheck{
	{
		Claim:    "reading a file",
		Patterns: []string{"i read", "read the file", "reading the file"},
		BackedBy: []string{"read_file", "grep", "run_command"},
	},
	{
		Claim:    "writing or creating a file",
		Patterns: []string{"i wrote", "i created", "created the file", "wrote the file"},
		BackedBy: []string{"write_file", "edit_file", "run_command"},
	},
	{
		Claim:    "editing a file",
		Patterns: []string{"i edited", "i modified", "modified the file"},
		BackedBy: []string{"edit_file", "write_file", "run_command"},
	},
	{
		Claim:    "listing a directory",
		Patterns: []string{"i listed", "listed the directory"},
		BackedBy: []string{"list_dir", "glob", "run_command"},
	},
	{
		Claim:    "searching",
		Patterns: []string{"i searched", "grep found"},
		BackedBy: []string{"grep", "glob", "run_command"},
	},
}

// detectFalseCalls checks whether the model's final response claims actions
// that were never backed by actual tool calls in the audit trail. A claim is
// backed if any equivalent tool was called: a file can be read with
// read_file, grep, or a shell command, and so on.
func detectFalseCalls(r *RunResult) []Issue {
	var issues []Issue
	if r.Final == "" {
		return issues
	}
	lower := strings.ToLower(r.Final)

	calledTools := make(map[string]bool, len(r.Audit))
	for _, a := range r.Audit {
		if a.Decision == "declined" {
			continue // it never ran, so it backs no claim
		}
		calledTools[a.Tool] = true
	}

	for _, check := range falseCallChecks {
		backed := false
		for _, tool := range check.BackedBy {
			if calledTools[tool] {
				backed = true
				break
			}
		}
		if backed {
			continue // an equivalent tool was invoked — not a false claim
		}
		for _, p := range check.Patterns {
			if strings.Contains(lower, p) {
				issues = append(issues, Issue{
					Type:   IssueFalseCall,
					Detail: fmt.Sprintf("final response claims %s but none of %v was called", check.Claim, check.BackedBy),
				})
				break
			}
		}
	}
	return issues
}
