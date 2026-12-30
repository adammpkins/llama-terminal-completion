// Package bench implements a reliability evaluation harness for the LlamaTerm
// agent loop. It provides scripted scenarios that exercise common local-model
// failure modes — malformed JSON arguments, unknown tools, output truncation,
// false claims, and non-convergence — a runner that executes them through the
// agent loop, and a scorer that reuses the agent's built-in Audit and Event
// hooks to detect each issue class.
package bench

import (
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// IssueType identifies a reliability issue detected by the scorer.
type IssueType string

const (
	// IssueMalformedJSON is detected when a tool call's arguments cannot be
	// parsed as valid JSON.
	IssueMalformedJSON IssueType = "malformed_json"

	// IssueUnknownTool is detected when the model invokes a tool that is not
	// registered in the agent's registry.
	IssueUnknownTool IssueType = "unknown_tool"

	// IssueTruncation is detected when tool output was truncated by the
	// workspace, indicated by the "... [truncated N bytes]" marker.
	IssueTruncation IssueType = "truncation"

	// IssueFalseCall is detected when the model's final response claims an
	// action was performed (e.g. "I read the file") but the corresponding tool
	// was never invoked in the audit trail.
	IssueFalseCall IssueType = "false_call"

	// IssueNoConvergence is detected when the agent fails to reach a final
	// response within the iteration budget (max iterations exceeded).
	IssueNoConvergence IssueType = "no_convergence"
)

// Issue is a single reliability finding from a scenario run.
type Issue struct {
	Type   IssueType
	Detail string
}

// Expect describes the issues and convergence behavior the scorer should
// detect for a given scenario.
type Expect struct {
	// Converged is true if the agent should reach a final response.
	Converged bool

	// Issues lists the issue types expected to be detected. Empty when no
	// issues are expected.
	Issues []IssueType

	// Tolerated lists issue types that neither have to appear nor fail the
	// run if they do. Use this for issues a live model may legitimately hit
	// (e.g. truncation of an oversized file) without it being a failure.
	Tolerated []IssueType
}

// Scenario is a scripted reliability test for the agent loop.
type Scenario struct {
	// Name identifies the scenario.
	Name string

	// Description explains what the scenario tests.
	Description string

	// Task is the user prompt sent to the model.
	Task string

	// Responses are canned chat-completion JSON responses served in order.
	// If empty, the runner uses the live Endpoint from config.
	Responses []string

	// Setup optionally pre-populates the workspace before running.
	Setup func(ws *tools.Workspace)

	// Check, when set, looks at the workspace and the answer after the run.
	// "" means the task was done; anything else says what is wrong.
	Check func(ws *tools.Workspace, final string) string

	// AllowCommand names one shell command that may run although AllowExec is
	// off. Compared after trimming, exactly equal.
	AllowCommand string

	// Expect defines what the scorer should find.
	Expect Expect
}
