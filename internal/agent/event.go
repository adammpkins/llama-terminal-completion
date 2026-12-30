package agent

import (
	"encoding/json"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// EventKind identifies the type of an agent Event.
type EventKind int

const (
	// EventStarted is emitted once when a turn begins.
	EventStarted EventKind = iota
	// EventToken carries a chunk of the assistant's natural-language output.
	EventToken
	// EventToolRequested is emitted when the model asks to call a tool, before
	// any confirmation or execution.
	EventToolRequested
	// EventToolResult is emitted after a tool runs (or is declined/errors).
	EventToolResult
	// EventError carries a fatal error that ends the turn.
	EventError
	// EventDone is emitted once when the turn completes, with the final content.
	EventDone
	// EventCompacted is emitted once when the agent proactively shrinks the
	// conversation (shortening old tool output and/or summarizing) before a
	// request; TokensBefore/TokensAfter carry the estimated prompt size.
	EventCompacted
	// EventNotice carries a remark for the user in Token, from what surrounds
	// the agent: the model does not see it.
	EventNotice
)

// Event is a structured signal emitted by the agent core. Frontends (the plain
// REPL and the Bubble Tea TUI) render these; the core never writes to stdout
// directly. This is what lets one agent back a polished UI and a line REPL.
type Event struct {
	Kind EventKind

	// Agent labels events emitted by a delegated subagent ("subagent"); empty
	// for the main agent.
	Agent string

	// Token holds assistant text for EventToken.
	Token string

	// Tool/Args describe a tool call for EventToolRequested and EventToolResult.
	Tool string
	Args string

	// RawArgs carries the full JSON arguments for tool events. Args is a
	// display summary that may be truncated; frontends that need the actual
	// arguments (e.g. to render a todo list) parse RawArgs instead.
	RawArgs json.RawMessage

	// Result is the tool's output for EventToolResult; Declined marks a
	// user-declined call.
	Result   string
	Declined bool

	// Final is the assistant's final content for EventDone.
	Final string

	// Usage reports token usage for the task (if available).
	Usage client.Usage

	// DurationMs is the wall‑clock time for the task in milliseconds.
	DurationMs int64

	// Cost is the monetary cost for the task (in USD).
	Cost float64

	// Err is the failure for EventError.
	Err error

	// Code carries a FailureCode as a plain string on coded events:
	// EventError when the turn failed with a structured code, and EventDone
	// when the turn ended via the retries-exhausted fallback. Empty for
	// ordinary events. Frontends render it (e.g. "error [unknown_tool]: ...").
	Code string

	// TokensBefore and TokensAfter report the estimated prompt size in tokens
	// around an EventCompacted.
	TokensBefore int
	TokensAfter  int

	// ContextTokens and ContextWindow tell an EventDone how full the model's
	// window is: the prompt and answer tokens of the last request the server
	// counted, and the window's size. Either is 0 when it is not known.
	ContextTokens int
	ContextWindow int
}
