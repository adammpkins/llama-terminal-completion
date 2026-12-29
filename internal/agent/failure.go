package agent

import "fmt"

// FailureCode identifies a structured failure of the agent loop. Frontends
// render the code (via Event.Code) so users can tell *why* a turn ended, and
// the headless CLI maps each terminal code to a distinct process exit code so
// scripts can react to specific failures.
type FailureCode string

const (
	// FailureMalformedToolCall marks a model response whose tool call could
	// not be used: the arguments were not valid JSON or did not match the
	// tool's parameter schema. It is an event-level diagnostic — the loop
	// feeds the error back to the model and retries; if the budget runs out
	// the run terminates as FailureRetriesExhausted instead.
	FailureMalformedToolCall FailureCode = "malformed_tool_call"

	// FailureUnknownTool marks a model response that called a tool which is
	// not registered. This is terminal immediately: there is no retry that
	// could make an unregistered tool appear.
	FailureUnknownTool FailureCode = "unknown_tool"

	// FailureTruncatedContext marks a response in which the server clearly
	// did not see the full prompt (a context-length error, finish_reason
	// "length", or Ollama/llama.cpp reporting a prompt_eval_count far below
	// the size sent), or an answer cut by its own output limit. The
	// loop compacts the history once and retries; a second truncation, or an
	// uncompactable history, ends the run here. A truncated run never reports
	// success.
	FailureTruncatedContext FailureCode = "truncated_context"

	// FailureLoopStopped marks a run stopped by a loop guard: the model
	// repeated the same tool call more than repetitionLimit times within the
	// last repetitionWindow calls, or the iteration cap was reached without
	// a final answer.
	FailureLoopStopped FailureCode = "loop_stopped"

	// FailureRetriesExhausted marks a run in which the model kept producing
	// unusable tool calls (malformed JSON or schema violations). After
	// maxAutoRetries consecutive failed rounds the loop makes one final
	// request with tools stripped and returns its plain-text answer under
	// this code.
	FailureRetriesExhausted FailureCode = "retries_exhausted"
)

// Headless process exit codes for `lt agent`. The table is the contract for
// scripting:
//
//	exit 0  success
//	exit 1  unexpected error (transport, config, ...) — the pre-existing code
//	exit 2  reserved
//	exit 3  retries_exhausted   — fallback plain-text answer produced (may be empty)
//	exit 4  unknown_tool        — model called a tool that is not registered
//	exit 5  truncated_context   — server context overflow, unrecoverable
//	exit 6  loop_stopped        — repetition spiral or iteration cap reached
//
// malformed_tool_call has no exit code of its own: it is a per-call
// diagnostic that always resolves to either recovery or retries_exhausted.
func (c FailureCode) ExitCode() int {
	switch c {
	case FailureRetriesExhausted:
		return 3
	case FailureUnknownTool:
		return 4
	case FailureTruncatedContext:
		return 5
	case FailureLoopStopped:
		return 6
	default:
		return 1
	}
}

// FailureError is the structured error returned by Run/RunTurn when a turn
// ends in a coded failure. The returned final content alongside it is
// best-effort: for FailureRetriesExhausted it holds the fallback plain-text
// answer; for the other codes it is empty.
type FailureError struct {
	Code FailureCode
	Msg  string
}

// Error implements error.
func (e *FailureError) Error() string {
	if e.Msg == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Msg)
}
