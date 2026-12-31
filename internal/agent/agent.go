// Package agent implements a bounded, confirmation-gated tool-use loop on top
// of the OpenAI-compatible client. It is intentionally not a fully autonomous
// coding agent: write/exec tools require confirmation, iterations are capped,
// tool output is truncated, and — when the model's context window is known —
// the prompt is kept under it by shortening old tool output and summarizing
// history before each request.
//
// Honest-failure contract: every model response is validated before its tool
// calls are executed (JSON parse, argument schema, registered-tool check),
// context overflow and output-limit truncation are detected and never
// reported as success (a reply cut by its own max_tokens is reported as such,
// since compaction cannot help it), and failures surface as structured
// agent.FailureError values with distinct codes (see failure.go) so frontends
// can render a specific diagnosis and the headless CLI can exit with a
// distinct, scriptable code.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	jsonschema "github.com/google/jsonschema-go/jsonschema"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/instructions"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// SubagentMaxIterations bounds the model round-trips of an agent whose steps
// nobody watches, unless the user set a limit. Other agents have none: the
// guards below end a run that goes in circles, and length alone says nothing.
const SubagentMaxIterations = 100

// maxAutoRetries is how many consecutive rounds in which at least one tool
// call failed validation (malformed JSON or schema mismatch) the loop retries
// by feeding the error back to the model, before falling back to one final
// plain-text request with tools stripped.
const maxAutoRetries = 2

// repetitionWindow and repetitionLimit implement the hybrid loop stop: if the
// same tool call (name + canonical arguments) would appear more than
// repetitionLimit times within the last repetitionWindow executed calls, the
// run ends as FailureLoopStopped before executing the next duplicate.
const (
	repetitionWindow = 10
	repetitionLimit  = 5
)

// nothingNewLimit catches longer circles than the window above: this many calls
// in a row that all ran before in this turn, with the same results.
const nothingNewLimit = 12

// DefaultSystemPrompt guides the model toward concise, tool-driven behavior.
const DefaultSystemPrompt = `You are a capable terminal assistant operating in an agentic loop.
You can call tools to read and modify files, run shell commands, and fetch URLs.
Plan briefly, then act using the available tools. Prefer reading before writing.
For multi-step work, keep your task list current with the todo_write tool: create it at the start, mark items in_progress as you begin them and completed as you finish them.
When the task is complete, stop calling tools and give a short summary of what you did.`

// DefaultPromptFor returns the default system prompt without the parts that
// name tools reg lacks (see --tools). Small models call whatever the prompt
// mentions, whether or not it is offered.
func DefaultPromptFor(reg *tools.Registry) string {
	if reg == nil {
		return DefaultSystemPrompt
	}
	lines := strings.Split(DefaultSystemPrompt, "\n")
	out := lines[:0]
	for _, line := range lines {
		if _, ok := reg.Get("todo_write"); !ok && strings.Contains(line, "todo_write") {
			continue
		}
		if _, ok := reg.Get("run_command"); !ok {
			line = strings.Replace(line, "You can call tools to read and modify files, run shell commands, and fetch URLs.",
				"You can act only through the tools you are given; there is no shell.", 1)
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// toolNames lists the tools of reg for an error message to the model.
func toolNames(reg *tools.Registry) string {
	var names []string
	for _, t := range reg.List() {
		names = append(names, t.Name())
	}
	return strings.Join(names, ", ")
}

// ConfirmFunc asks the user to approve a side-effecting action. action is a
// short label (e.g. the tool name) and detail is the specifics (command text
// or a diff preview). It returns true to proceed.
type ConfirmFunc func(action, detail string) (bool, error)

// ReviewFunc is ConfirmFunc for a change to one file, which the user may also
// accept in part. The answer has one entry per hunk, true to keep it; nil
// declines everything.
type ReviewFunc func(action, detail string, hs []hunks.Hunk) ([]bool, error)

// ToolCall describes a single tool invocation as seen by the PreTool and
// PostTool hooks. Result and Err are populated only for PostTool (after the
// tool has run); PreTool sees them zero-valued.
type ToolCall struct {
	Tool   string
	Args   json.RawMessage
	Risk   tools.RiskLevel
	Result string
	Err    error
}

// TaskMetrics aggregates token usage, duration, and cost for a task.
type TaskMetrics struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	DurationMs       int64
	Cost             float64 // currently always $0 for local models
}

// ModelOption is one model a subagent can be pinned to.
type ModelOption struct {
	Name          string
	GoodFor       string // hint for the orchestrating model, may be empty
	Client        *client.Client
	ContextWindow int // 0 = unknown
	MaxTokens     int // 0 = same as the parent
	// AnswerLimit, if set, gives MaxTokens for a window that is only known once
	// the model is loaded.
	AnswerLimit func(window int) int
}

// Agent runs the tool-use loop.
type Agent struct {
	Client   *client.Client
	Registry *tools.Registry
	// MaxIterations bounds the model round-trips of a turn; 0 means no limit.
	MaxIterations int
	MaxTokens     int
	// RetryCutAnswer asks once more when an answer ran into MaxTokens, with up
	// to twice the room if the window has it. A thinking model that went round
	// in circles usually does not do so again.
	RetryCutAnswer bool
	// ContextWindow is the number of tokens the serving model accepts; 0
	// means unknown, in which case no proactive compaction happens (only the
	// react-to-overflow path applies).
	ContextWindow int
	Temperature   float64
	SystemPrompt  string
	// Dir is the folder whose AGENTS.md applies; "" is the current one.
	Dir string
	// Confirm is called before executing any tool whose Risk is >= RiskWrite.
	// It blocks the calling goroutine until the user decides; frontends choose
	// how (the REPL reads stdin; the TUI blocks on a channel filled by the UI).
	// If nil, such tools are auto-approved.
	Confirm ConfirmFunc
	// Review, when non-nil, is asked instead of Confirm about a tool call whose
	// effect on one file is known beforehand (tools.Planner).
	Review ReviewFunc
	// PreTool, when non-nil, is called before confirmation and execution of
	// every tool call. Returning an error blocks the call: the tool does not
	// run, the model is told not to retry it unchanged, and the call counts
	// toward the repetition guard.
	PreTool func(context.Context, ToolCall) error
	// PostTool, when non-nil, is called after every tool call that executed
	// (including ones that returned an error). Non-empty return text is
	// appended to the tool result the model sees, after a blank line. The
	// emitted EventToolResult keeps the tool's own result.
	PostTool func(context.Context, ToolCall) string
	// Emit receives structured events as the turn progresses. The core never
	// writes to stdout directly — frontends render these. If nil, events are
	// dropped (headless use).
	Emit func(Event)
	// Audit, if set, is called once per tool invocation for logging.
	Audit func(AuditEntry)
	// Stream, when true, streams the model's natural-language turns as
	// EventToken events (tool calls are still reassembled before execution).
	Stream  bool
	Metrics TaskMetrics
	// WindowFunc, if set, is asked once, after the first reply, when
	// ContextWindow is still 0: servers such as Ollama only know the window
	// once the model is loaded.
	WindowFunc func(context.Context) int
	// Models lists the models a delegated subagent can be pinned to through
	// the delegate_task model parameter; empty disables pinning and the tool's
	// schema omits the parameter.
	Models []ModelOption
	// Acquire, when set, holds a slot on the model a subagent will run on for
	// the subagent's whole run: called with the option's Name for a pinned
	// subagent, or "" for the parent's own model, which nobody holds
	// meanwhile. The returned release always runs, even when the subagent
	// fails; an error aborts the delegation before anything runs. May be nil.
	Acquire func(ctx context.Context, model string) (release func(), err error)

	pinned      TaskMetrics // the part of Metrics that pinned subagents used
	windowAsked bool
	tokenScale  float64 // real tokens per estimated token; 0 = not known yet
	lastContext int     // prompt and answer tokens of the last counted request
}

// continueNudge is sent once when the model stops with an empty answer.
const continueNudge = "Continue with the task. If it is already complete, briefly summarize what you did."

// textCallNudge is sent once when the model wrote a tool call as text instead
// of making it; %s is the tool name.
const textCallNudge = "Your call of %s was written as text and was not run. Make it through the tool interface now, or answer in plain words if you need no tool."

// add adds what m counted, times sign.
func (t *TaskMetrics) add(m TaskMetrics, sign int) {
	t.PromptTokens += sign * m.PromptTokens
	t.CompletionTokens += sign * m.CompletionTokens
	t.TotalTokens += sign * m.TotalTokens
	t.DurationMs += int64(sign) * m.DurationMs
	t.Cost += float64(sign) * m.Cost
}

// addUsage adds the tokens of one reply to the task's metrics.
func (a *Agent) addUsage(u client.Usage) {
	a.Metrics.PromptTokens += u.PromptTokens
	a.Metrics.CompletionTokens += u.CompletionTokens
	a.Metrics.TotalTokens += u.TotalTokens
	if u.PromptTokens > 0 {
		a.lastContext = u.PromptTokens + u.CompletionTokens
	}
}

// auditTask writes the task_metrics row that closes a task, failed ones
// included: they cost tokens too. What subagents used on another model has
// rows of its own, so the log adds up per model.
func (a *Agent) auditTask(err error) {
	own := a.Metrics
	own.add(a.pinned, -1)
	row := AuditEntry{Tool: "task_metrics", Decision: "executed", Usage: client.Usage{PromptTokens: own.PromptTokens, CompletionTokens: own.CompletionTokens, TotalTokens: own.TotalTokens}, DurationMs: own.DurationMs, Cost: own.Cost}
	if err != nil {
		row.Decision, row.Error = "error", err.Error()
	}
	a.audit(row)
}

// emit delivers an event to the configured handler, if any.
func (a *Agent) emit(e Event) {
	if e.Kind == EventDone {
		e.ContextTokens, e.ContextWindow = a.lastContext, a.ContextWindow
	}
	if a.Emit != nil {
		a.Emit(e)
	}
}

// emitFailure emits an EventError carrying the structured failure code.
func (a *Agent) emitFailure(fe *FailureError) {
	a.emit(Event{Kind: EventError, Code: string(fe.Code), Err: fe})
}

// Run executes the loop for the given task and returns the model's final
// natural-language response.
func (a *Agent) Run(ctx context.Context, task string) (string, error) {
	// reset metrics for a new task
	a.Metrics, a.pinned = TaskMetrics{}, TaskMetrics{}
	sys := a.SystemPrompt
	if sys == "" {
		sys = DefaultPromptFor(a.Registry)
	}
	sys = a.withInstructions(sys)
	messages := []client.ChatMessage{
		{Role: "system", Content: sys},
		{Role: "user", Content: task},
	}
	_, out, err := a.loop(ctx, messages)
	a.auditTask(err)
	return out, err
}

// RunTurn runs one agentic turn against an existing conversation history (which
// must already include a system message and the latest user message). It
// returns the updated history (including the assistant's reply and any tool
// messages) and the assistant's final content. This is what the agentic chat
// REPL uses to preserve context across turns.
func (a *Agent) RunTurn(ctx context.Context, history []client.ChatMessage) ([]client.ChatMessage, string, error) {
	// reset metrics for a new turn/task
	a.Metrics, a.pinned = TaskMetrics{}, TaskMetrics{}
	if len(history) > 0 && history[0].Role == "system" {
		history[0].Content = a.withInstructions(history[0].Content)
	}
	messages, out, err := a.loop(ctx, history)
	a.auditTask(err)
	if err != nil {
		messages = answerOpenCalls(messages)
	}
	return dropReasoning(messages, len(messages)), out, err
}

// withInstructions tells the model which folder it works in, and adds the
// AGENTS.md that applies there.
func (a *Agent) withInstructions(system string) string {
	dir := a.Dir
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return system
		}
	}
	return instructions.AppendToSystemPrompt(instructions.WithFolder(system, dir), dir)
}

// answerOpenCalls gives every tool call of the last assistant message that has
// no result one. Servers refuse a conversation in which a call stays open, so
// a turn that failed half-way could not be continued.
func answerOpenCalls(messages []client.ChatMessage) []client.ChatMessage {
	last := len(messages) - 1
	answered := map[string]bool{}
	for last >= 0 && messages[last].Role == "tool" {
		answered[messages[last].ToolCallID] = true
		last--
	}
	if last < 0 {
		return messages
	}
	for _, call := range messages[last].ToolCalls {
		if !answered[call.ID] {
			messages = append(messages, client.ChatMessage{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: notRun})
		}
	}
	return messages
}

// notRun is the result of a tool call that the end of the run came before.
const notRun = "This call was not run: the run ended before it."

// loop drives the tool-use loop over the given messages, returning the final
// messages and the assistant's last content.
func (a *Agent) loop(ctx context.Context, messages []client.ChatMessage) ([]client.ChatMessage, string, error) {
	defs := a.Registry.Definitions()
	validators := buildValidators(defs)

	a.emit(Event{Kind: EventStarted})

	nudged := false
	textNudged := false      // the model already got its one ask to make a text call real
	overflowRetried := false // compact-once guard: at most one compaction per turn
	compactedTo := 0         // estimate after the last proactive compaction attempt
	maxTokens := a.MaxTokens // limit for the next answer
	answerRetried := false   // the answer in progress already had its second try
	consecutiveFailedRounds := 0
	var recentCalls []string             // canonical keys of recently executed tool calls
	seen := map[[sha256.Size]byte]bool{} // executed calls with their results
	nothingNew := 0                      // calls in a row that were all in seen

	for iter := 0; a.MaxIterations <= 0 || iter < a.MaxIterations; iter++ {
		if err := ctx.Err(); err != nil {
			a.emit(Event{Kind: EventError, Err: err})
			return messages, "", err
		}
		// Proactive compaction: keep the request inside the known window. The
		// history must have grown by a tenth of the window since the last
		// attempt, so one that cannot shrink does not cost a summary call
		// every round.
		if a.ContextWindow > 0 {
			if est := a.estimate(messages, defs); est > a.compactLimit() && est-compactedTo >= a.ContextWindow/10 {
				if compacted, ok := a.compactOnce(ctx, messages, defs); ok {
					messages = compacted
					clear(seen) // what was dropped may be read again
					nothingNew = 0
				}
				compactedTo = a.estimate(messages, defs)
			}
		}

		opts := client.CompletionOptions{
			MaxTokens:   maxTokens,
			Temperature: a.Temperature,
			Tools:       defs,
			ToolChoice:  "auto",
			Context:     ctx,
		}

		var (
			msg          client.ChatMessage
			finishReason string
			usage        client.Usage
		)
		start := time.Now()
		if a.Stream {
			// Stream natural-language content live; tool calls are reassembled.
			res, err := a.Client.ChatCompletionStreamWithOptions(messages, opts, func(s string) {
				a.emit(Event{Kind: EventToken, Token: s})
			})
			elapsed := time.Since(start)
			// Accumulate duration; token usage is reported by servers such as
			// Ollama in the final stream chunk and added below.
			elapsedMs := elapsed.Milliseconds()
			if elapsedMs == 0 {
				elapsedMs = 1
			}
			a.Metrics.DurationMs += elapsedMs
			if err != nil {
				if a.contextOverflow(err) {
					if !overflowRetried {
						if compacted, ok := a.compactAfterOverflow(ctx, messages, defs); ok {
							overflowRetried = true
							messages = compacted
							clear(seen) // what was dropped may be read again
							nothingNew = 0
							continue
						}
					}
					fe := &FailureError{Code: FailureTruncatedContext, Msg: err.Error()}
					a.emitFailure(fe)
					return messages, "", fe
				}
				a.emit(Event{Kind: EventError, Err: err})
				return messages, "", err
			}
			msg = client.ChatMessage{
				Role: "assistant", Content: res.Content, ToolCalls: res.ToolCalls,
				Reasoning: res.Reasoning, ReasoningContent: res.ReasoningContent,
			}
			finishReason = res.FinishReason
			usage = res.Usage
			// Accumulate token usage.
			a.addUsage(res.Usage)
		} else {
			resp, err := a.Client.ChatCompletionWithOptions(messages, opts)
			elapsed := time.Since(start)
			if err != nil {
				if a.contextOverflow(err) {
					if !overflowRetried {
						if compacted, ok := a.compactAfterOverflow(ctx, messages, defs); ok {
							overflowRetried = true
							messages = compacted
							clear(seen) // what was dropped may be read again
							nothingNew = 0
							continue
						}
					}
					fe := &FailureError{Code: FailureTruncatedContext, Msg: err.Error()}
					a.emitFailure(fe)
					return messages, "", fe
				}
				a.emit(Event{Kind: EventError, Err: err})
				return messages, "", err
			}
			if len(resp.Choices) == 0 {
				err := fmt.Errorf("model returned no choices")
				a.emit(Event{Kind: EventError, Err: err})
				return messages, "", err
			}
			msg = resp.Choices[0].Message
			finishReason = resp.Choices[0].FinishReason
			usage = resp.Usage
			// Accumulate token usage.
			a.addUsage(resp.Usage)
			// Accumulate duration.
			elapsedMs := elapsed.Milliseconds()
			if elapsedMs == 0 {
				elapsedMs = 1
			}
			a.Metrics.DurationMs += elapsedMs
			if strings.TrimSpace(msg.Content) != "" {
				a.emit(Event{Kind: EventToken, Token: msg.Content})
			}
		}

		// The model is loaded by now, so its window is known. That can raise the
		// limit for one answer, and an answer cut off by the old one gets
		// another try.
		truncated := responseTruncated(finishReason, usage, messages, defs)
		limitHit := truncated && outputLimitHit(maxTokens, finishReason, usage, msg)
		if a.ContextWindow == 0 && a.WindowFunc != nil && !a.windowAsked {
			a.windowAsked = true
			a.ContextWindow = a.WindowFunc(ctx)
			larger := a.MaxTokens > maxTokens
			maxTokens = a.MaxTokens
			if limitHit && larger {
				continue
			}
		}

		// Truncation check: the server did not process the full prompt, or the
		// answer itself ran out of its output budget. Such a response is never
		// accepted as a final answer. A reply cut by its own max_tokens cannot
		// be fixed by compaction, only by another try; a prompt overflow gets
		// one compaction-and-retry; anything after that fails honestly.
		if truncated {
			// An answer that is mostly text people already saw is no thinking or
			// tool call that needed more room: usually the model repeats itself.
			mostlyText := len(msg.Content)/4 > maxTokens/2
			if limitHit && a.RetryCutAnswer && !answerRetried && !mostlyText {
				answerRetried = true
				maxTokens = a.retryLimit(usage, messages, defs)
				if strings.TrimSpace(msg.Content) != "" {
					a.emit(Event{Kind: EventToken, Token: "\n\n[the answer was cut off, trying again]\n\n"})
				}
				continue
			}
			if limitHit {
				fe := &FailureError{
					Code: FailureTruncatedContext,
					Msg:  fmt.Sprintf("the answer hit the output limit (max_tokens %d) before it was finished. Ask for it in smaller steps, or raise agent_max_tokens in the config or LT_AGENT_MAX_TOKENS", maxTokens),
				}
				a.emitFailure(fe)
				return messages, "", fe
			}
			if !overflowRetried {
				if compacted, ok := a.compactAfterOverflow(ctx, messages, defs); ok {
					overflowRetried = true
					messages = compacted
					clear(seen) // what was dropped may be read again
					nothingNew = 0
					continue
				}
			}
			fe := &FailureError{
				Code: FailureTruncatedContext,
				Msg:  "the server truncated the conversation to fit its context window and compaction did not recover it",
			}
			a.emitFailure(fe)
			return messages, "", fe
		}

		a.calibrate(usage, messages, defs)
		maxTokens, answerRetried = a.MaxTokens, false

		// The thinking stays with its tool calls until the turn is over. A model
		// that does not get it back starts to think from the beginning after
		// every call.
		messages = append(messages, msg)

		// No tool calls => the model is done...
		if len(msg.ToolCalls) == 0 {
			// ...unless it returned an empty final turn. Some reasoning models
			// intermittently emit no content and no tool calls mid-task; nudge
			// once before giving up to avoid stopping prematurely.
			if strings.TrimSpace(msg.Content) == "" && !nudged {
				nudged = true
				messages = append(messages, client.ChatMessage{
					Role:    "user",
					Content: continueNudge,
				})
				continue
			}
			// ...or unless the whole answer is a tool call written as text.
			// Ask once for the real call; a second time fails the run.
			if name, ok := textToolCall(msg.Content, a.Registry); ok {
				args := msg.Content
				if len(args) > 2000 {
					args = args[:2000]
				}
				a.audit(AuditEntry{Tool: name, Args: args, Decision: "text_call"})
				if !textNudged {
					textNudged = true
					messages = append(messages, client.ChatMessage{
						Role:    "user",
						Content: fmt.Sprintf(textCallNudge, name),
					})
					continue
				}
				fe := &FailureError{
					Code: FailureRetriesExhausted,
					Msg:  fmt.Sprintf("the model keeps writing its tool calls as text (%s) instead of making them; the server or the model may not support tool calls", name),
				}
				a.emitFailure(fe)
				return messages, "", fe
			}
			a.emit(Event{Kind: EventDone, Final: msg.Content, Usage: client.Usage{PromptTokens: a.Metrics.PromptTokens, CompletionTokens: a.Metrics.CompletionTokens, TotalTokens: a.Metrics.TotalTokens}, DurationMs: a.Metrics.DurationMs, Cost: a.Metrics.Cost})
			return messages, msg.Content, nil
		}
		nudged = false     // made progress via tools; reset the nudge budget
		textNudged = false // a real call happened; the model can make them

		// Validate every call in the batch before executing any of them, so a
		// bad call can never leave its siblings' results unanswered.
		type preparedCall struct {
			call     client.ToolCall
			tool     tools.Tool
			args     json.RawMessage
			feedback string // non-empty => validation failed; feed back, don't execute
			unknown  bool   // the tool is not registered
		}
		roundFailed := false
		unknownTool := ""
		prepared := make([]preparedCall, 0, len(msg.ToolCalls))
		for _, call := range msg.ToolCalls {
			name := call.Function.Name
			tool, ok := a.Registry.Get(name)
			if !ok {
				if a.Registry.Hidden(name) {
					// Read-only mode: the tool exists but is hidden. Feed back
					// an explanation (like a schema violation) instead of
					// failing terminally.
					roundFailed = true
					prepared = append(prepared, preparedCall{
						call:     call,
						feedback: fmt.Sprintf("tool %q is not available in read-only mode; describe the change instead of making it", name),
					})
					continue
				}
				// Tell the model which tools exist and let it try again; the
				// run fails once the retry budget is spent.
				roundFailed = true
				unknownTool = name
				prepared = append(prepared, preparedCall{
					call:     call,
					unknown:  true,
					feedback: fmt.Sprintf("there is no tool %q; the available tools are: %s", name, toolNames(a.Registry)),
				})
				continue
			}
			pc := preparedCall{call: call, tool: tool}
			if raw, verr := validateArgs(validators[name], call.Function.Arguments); verr != "" {
				roundFailed = true
				pc.feedback = verr
			} else {
				pc.args = raw
			}
			prepared = append(prepared, pc)
		}

		// Execute each valid call; feed validation errors back as tool results
		// (every tool_call id must get a role:"tool" reply before the next
		// request).
		for _, pc := range prepared {
			name := pc.call.Function.Name
			rawArgs := json.RawMessage(pc.call.Function.Arguments)
			if pc.feedback != "" {
				a.emit(Event{Kind: EventToolRequested, Tool: name, Args: summarizeArgs(pc.call.Function.Arguments), RawArgs: rawArgs})
				a.emit(Event{Kind: EventToolResult, Tool: name, Result: pc.feedback, Err: errors.New(pc.feedback), RawArgs: rawArgs})
				decision := "error"
				if pc.unknown {
					decision = "unknown_tool"
				}
				a.audit(AuditEntry{Tool: name, Args: pc.call.Function.Arguments, Decision: decision, Error: pc.feedback})
				messages = append(messages, client.ChatMessage{
					Role:       "tool",
					ToolCallID: pc.call.ID,
					Name:       name,
					Content:    pc.feedback,
				})
				continue
			}

			// Repetition guard: stop before executing a call that would push
			// the same name+arguments past repetitionLimit inside the window.
			key := canonicalCallKey(name, string(pc.args))
			if prior := countRecent(recentCalls, key); prior >= repetitionLimit {
				fe := &FailureError{
					Code: FailureLoopStopped,
					Msg: fmt.Sprintf("model repeated the same call %s %d times within the last %d calls",
						name, prior+1, repetitionWindow),
				}
				a.emitFailure(fe)
				return messages, "", fe
			}

			result, executed := a.executeToolCall(ctx, pc.tool, pc.call, pc.args)
			messages = append(messages, client.ChatMessage{
				Role:       "tool",
				ToolCallID: pc.call.ID,
				Name:       name,
				Content:    result,
			})
			// Only calls that actually ran count toward the repetition window;
			// a decline is the user actively steering, not a model spiral.
			if executed {
				recentCalls = append(recentCalls, key)
				if len(recentCalls) > repetitionWindow {
					recentCalls = recentCalls[len(recentCalls)-repetitionWindow:]
				}
				sum := sha256.Sum256([]byte(key + "\x00" + result))
				if seen[sum] {
					nothingNew++
				} else {
					seen[sum] = true
					nothingNew = 0
				}
				if nothingNew >= nothingNewLimit {
					fe := &FailureError{
						Code: FailureLoopStopped,
						Msg:  fmt.Sprintf("model went in circles: its last %d calls all ran before, with the same results", nothingNew),
					}
					a.emitFailure(fe)
					return messages, "", fe
				}
			} else {
				// The thinking so far argues for what was just refused. A model
				// that reads it again asks for the same thing over and over.
				messages = client.WithoutReasoning(messages)
			}
		}

		if roundFailed {
			consecutiveFailedRounds++
			if consecutiveFailedRounds > maxAutoRetries {
				if unknownTool != "" {
					fe := &FailureError{
						Code: FailureUnknownTool,
						Msg:  fmt.Sprintf("model kept calling unknown tool %q", unknownTool),
					}
					a.emitFailure(fe)
					return messages, "", fe
				}
				// Budget spent: one final request with tools stripped.
				final, ferr := a.fallbackPlainText(ctx, messages)
				if ferr != nil {
					a.emit(Event{Kind: EventError, Err: ferr})
					return messages, "", ferr
				}
				a.emit(Event{Kind: EventDone, Final: final, Code: string(FailureRetriesExhausted), Usage: client.Usage{PromptTokens: a.Metrics.PromptTokens, CompletionTokens: a.Metrics.CompletionTokens, TotalTokens: a.Metrics.TotalTokens}, DurationMs: a.Metrics.DurationMs, Cost: a.Metrics.Cost})
				fe := &FailureError{
					Code: FailureRetriesExhausted,
					Msg:  "model kept producing unusable tool calls; fell back to a plain-text answer",
				}
				return messages, final, fe
			}
			// The validation errors were fed back as role:"tool" results above;
			// the next round is the retry.
			continue
		}
		consecutiveFailedRounds = 0
	}

	fe := &FailureError{
		Code: FailureLoopStopped,
		Msg:  fmt.Sprintf("agent stopped after reaching max iterations (%d)", a.MaxIterations),
	}
	a.emitFailure(fe)
	return messages, "", fe
}

// AuditEntry records a single tool invocation for the audit log.
type AuditEntry struct {
	Tool     string `json:"tool"`
	Args     string `json:"args"`
	Decision string `json:"decision"` // "executed" | "partial" | "declined" | "blocked" | "error" | "unknown_tool" | "text_call"
	Result   string `json:"result,omitempty"`
	Error    string `json:"error,omitempty"`
	// Model is the model that handled the call; audit fills it from the
	// agent's client when empty, so every row carries it.
	Model      string       `json:"model,omitempty"`
	Usage      client.Usage `json:"usage,omitempty"`
	DurationMs int64        `json:"duration_ms,omitempty"`
	Cost       float64      `json:"cost,omitempty"`
	// Agent labels rows written by a delegated subagent ("subagent"); empty
	// for the main agent.
	Agent string `json:"agent,omitempty"`
}

// executeToolCall confirms (if needed) and executes an already-resolved and
// validated tool call, returning the string to feed back to the model (errors
// included as text so the model can adapt rather than the loop aborting) and
// whether the tool actually ran (false when the user declined or confirmation
// errored — such calls are excluded from the repetition window). Each call is
// recorded via the optional Audit hook.
func (a *Agent) executeToolCall(ctx context.Context, tool tools.Tool, call client.ToolCall, args json.RawMessage) (string, bool) {
	name := tool.Name()
	if ctx.Err() != nil {
		return notRun, false
	}
	entry := AuditEntry{Tool: name, Args: call.Function.Arguments}

	a.emit(Event{Kind: EventToolRequested, Tool: name, Args: summarizeArgs(call.Function.Arguments), RawArgs: args})

	// PreTool hook: may block the call before confirmation or execution.
	if a.PreTool != nil {
		hookErr := a.PreTool(ctx, ToolCall{Tool: name, Args: args, Risk: tool.Risk()})
		if hookErr != nil {
			entry.Decision = "blocked"
			entry.Error = hookErr.Error()
			a.audit(entry)
			a.emit(Event{Kind: EventToolResult, Tool: name, Result: hookErr.Error(), Err: hookErr, RawArgs: args})
			// executed=true so a repeated identical call trips the guard.
			return fmt.Sprintf("This call was blocked by a rule the user set: %v. Do not get the same effect another way, such as through a shell command. If the task needs it, stop and tell the user what was blocked.", hookErr), true
		}
	}

	run, decision := toolFunc(tool.Execute), "executed"
	if tool.Risk() >= tools.RiskWrite && a.Confirm != nil {
		ok, reviewed, partial, err := a.approve(tool, args)
		if err != nil {
			entry.Decision = "error"
			entry.Error = err.Error()
			a.audit(entry)
			a.emit(Event{Kind: EventToolResult, Tool: name, Result: "error obtaining confirmation", Err: err, RawArgs: args})
			return fmt.Sprintf("Error obtaining confirmation: %v", err), false
		}
		if !ok {
			entry.Decision = "declined"
			a.audit(entry)
			a.emit(Event{Kind: EventToolResult, Tool: name, Declined: true, RawArgs: args})
			return "The user declined this call. Do not get the same effect another way. Continue with what does not need it, or stop and ask the user what they want.", false
		}
		if reviewed != nil {
			run = reviewed
		}
		if partial {
			decision = "partial"
		}
	}

	out, err := run(ctx, args)
	toolOut := out // preserve the tool's own output for the event and audit

	// PostTool hook: runs after the tool executed (success or failure). Its
	// note is appended to the model-facing result; the event keeps the tool's
	// own output.
	if a.PostTool != nil {
		note := a.PostTool(ctx, ToolCall{Tool: name, Args: args, Risk: tool.Risk(), Result: toolOut, Err: err})
		if note != "" {
			if toolOut != "" {
				out = toolOut + "\n\n" + note
			} else {
				out = note
			}
		}
	}

	if err != nil {
		entry.Decision = "error"
		entry.Error = err.Error()
		entry.Result = truncateAudit(toolOut)
		a.audit(entry)
		a.emit(Event{Kind: EventToolResult, Tool: name, Result: toolOut, Err: err, RawArgs: args})
		if out != "" {
			return fmt.Sprintf("Error: %v\nOutput:\n%s", err, out), true
		}
		return fmt.Sprintf("Error: %v", err), true
	}
	entry.Decision = decision
	entry.Result = truncateAudit(toolOut)
	a.audit(entry)
	a.emit(Event{Kind: EventToolResult, Tool: name, Result: toolOut, RawArgs: args})
	return out, true
}

// toolFunc is the signature of tools.Tool.Execute.
type toolFunc func(ctx context.Context, args json.RawMessage) (string, error)

// approve asks the user about one call. A file change that they reviewed comes
// with a function that must run instead of the tool: it writes only what they
// accepted, and nothing when the file changed meanwhile. partial tells that
// they refused some of it.
func (a *Agent) approve(tool tools.Tool, args json.RawMessage) (ok bool, run toolFunc, partial bool, err error) {
	name := tool.Name()
	detail := confirmDetail(name, args)
	planner, plans := tool.(tools.Planner)
	if a.Review == nil || !plans {
		ok, err := a.Confirm(name, detail)
		return ok, nil, false, err
	}
	change, err := planner.Plan(args)
	var hs []hunks.Hunk
	if err == nil {
		hs = hunks.Diff(change.Old, change.New, 3)
	}
	if len(hs) == 0 {
		// Nothing to choose from; the tool reports what is wrong, if anything.
		ok, err := a.Confirm(name, detail)
		return ok, nil, false, err
	}
	accept, err := a.Review(name, detail, hs)
	if err != nil {
		return false, nil, false, err
	}
	var refused []hunks.Hunk
	for i, h := range hs {
		if i >= len(accept) || !accept[i] {
			refused = append(refused, h)
		}
	}
	switch len(refused) {
	case 0:
		return true, func(ctx context.Context, args json.RawMessage) (string, error) {
			if err := change.Check(); err != nil {
				return "", err
			}
			return tool.Execute(ctx, args)
		}, false, nil
	case len(hs):
		return false, nil, false, nil
	}
	text, err := hunks.Apply(change.Old, change.New, hs, accept)
	if err != nil {
		return false, nil, false, err
	}
	return true, func(context.Context, json.RawMessage) (string, error) {
		if err := change.Write(text); err != nil {
			return "", err
		}
		diff := hunks.Unified(filepath.ToSlash(change.Path), refused)
		if len(diff) > maxRefusedDiff {
			diff = strings.ToValidUTF8(diff[:maxRefusedDiff], "") + "\n[shortened]"
		}
		return fmt.Sprintf("The user accepted only part of this change: %d of %d hunks were written to %s. Read the file again before editing it further, and do not make the refused changes another way. Refused hunks:\n%s",
			len(hs)-len(refused), len(hs), change.Path, diff), nil
	}, true, nil
}

// maxRefusedDiff limits the refused hunks the model is shown, in bytes.
const maxRefusedDiff = 4000

// audit invokes the Audit hook if one is configured. It stamps the entry
// with this agent's model first, so every row — tool calls, unknown tools,
// task_metrics — carries it.
func (a *Agent) audit(e AuditEntry) {
	if e.Model == "" && a.Client != nil {
		e.Model = a.Client.Model
	}
	if a.Audit != nil {
		a.Audit(e)
	}
}

// truncateAudit bounds the size of audited result text.
func truncateAudit(s string) string {
	const max = 2000
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// summarizeArgs renders a compact one-line view of tool arguments for display.
func summarizeArgs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return ""
	}
	const max = 120
	raw = strings.ReplaceAll(raw, "\n", " ")
	if len(raw) > max {
		return raw[:max] + "…"
	}
	return raw
}

// confirmDetail produces a human-readable detail string for the confirm prompt.
func confirmDetail(name string, args json.RawMessage) string {
	switch name {
	case "run_command":
		var a struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(args, &a) == nil && a.Command != "" {
			return a.Command
		}
	case "edit_file":
		var a struct {
			Path string `json:"path"`
			Old  string `json:"old"`
			New  string `json:"new"`
		}
		if json.Unmarshal(args, &a) == nil {
			return fmt.Sprintf("%s\n%s", a.Path, tools.PreviewEdit(a.Old, a.New))
		}
	case "write_file":
		var a struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if json.Unmarshal(args, &a) == nil {
			return fmt.Sprintf("%s (%d bytes)", a.Path, len(a.Content))
		}
	}
	return string(args)
}

// buildValidators compiles a JSON Schema validator for every registered tool
// that declares parameters. Tools whose schema fails to parse or resolve are
// skipped: validation is best-effort, and a call is still executed (its
// arguments are passed through) when no validator is available.
func buildValidators(defs []client.Tool) map[string]*jsonschema.Resolved {
	out := make(map[string]*jsonschema.Resolved, len(defs))
	for _, d := range defs {
		raw := d.Function.Parameters
		if len(raw) == 0 {
			continue
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(raw, &s); err != nil {
			continue
		}
		resolved, err := s.Resolve(nil)
		if err != nil {
			continue
		}
		out[d.Function.Name] = resolved
	}
	return out
}

// validateArgs parses the raw argument string and checks it against the tool's
// parameter schema (when one compiled). It returns the parsed arguments and a
// human-readable problem description ("" when valid). An empty argument string
// is treated as {}.
func validateArgs(resolved *jsonschema.Resolved, raw string) (json.RawMessage, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "{}"
	}
	var instance any
	if err := json.Unmarshal([]byte(raw), &instance); err != nil {
		return nil, fmt.Sprintf("invalid JSON arguments: %v", err)
	}
	if resolved != nil {
		if err := resolved.Validate(instance); err != nil {
			return nil, fmt.Sprintf("arguments do not match the tool schema: %v", err)
		}
	}
	return json.RawMessage(raw), ""
}

// canonicalCallKey renders a stable identity for a tool call: the name plus
// the arguments re-marshaled with sorted keys, so {"a":1,"b":2} and
// {"b":2,"a":1} compare equal.
func canonicalCallKey(name, args string) string {
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return name + "(" + args + ")"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return name + "(" + args + ")"
	}
	return name + "(" + string(b) + ")"
}

// countRecent counts occurrences of key in the recent-call window.
func countRecent(calls []string, key string) int {
	n := 0
	for _, c := range calls {
		if c == key {
			n++
		}
	}
	return n
}

// responseTruncated reports whether the server clearly did not process the
// full prompt we sent. Two signals:
//
//   - finish_reason "length": the completion was cut short because the input
//     was silently clipped by a server without overflow handling (a reply cut
//     by its own max_tokens is detected separately by outputLimitHit);
//   - Ollama/llama.cpp report prompt_eval_count: when the server evaluated far
//     fewer prompt tokens than the size of what we sent, it truncated the
//     context to fit its window.
//
// The token estimate is deliberately rough (characters/4 over messages plus
// tool definitions); it only needs to be large enough that a real truncation
// stands out from estimation noise.
func responseTruncated(finishReason string, usage client.Usage, messages []client.ChatMessage, defs []client.Tool) bool {
	if finishReason == "length" {
		return true
	}
	if usage.PromptEvalCount > 0 {
		est := estimatePromptTokens(messages, defs)
		if float64(usage.PromptEvalCount) < 0.75*float64(est) && est-usage.PromptEvalCount > 64 {
			return true
		}
	}
	return false
}

// outputLimitHit reports whether a "length" finish reason was caused by the
// reply exhausting its limit rather than the prompt overflowing the window:
// the answer was cut mid-flight, and compacting the history cannot help it.
func outputLimitHit(limit int, finishReason string, usage client.Usage, msg client.ChatMessage) bool {
	if finishReason != "length" || limit <= 0 {
		return false
	}
	if usage.CompletionTokens >= limit {
		return true
	}
	// Servers that report no usage at all: fall back to the reply's size in
	// bytes (content plus tool arguments, ~4 bytes per token).
	if usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.TotalTokens == 0 {
		bytes := len(msg.Content)
		for _, tc := range msg.ToolCalls {
			bytes += len(tc.Function.Arguments)
		}
		return bytes/4 >= limit*80/100
	}
	return false
}

// retryLimit is the limit for the second try of an answer that ran into
// MaxTokens: twice as much, as far as the prompt leaves room in the window. A
// model that used up 65536 tokens is lost in thought, and more would only take
// longer.
func (a *Agent) retryLimit(usage client.Usage, messages []client.ChatMessage, defs []client.Tool) int {
	prompt := usage.PromptTokens
	if prompt == 0 {
		prompt = a.estimate(messages, defs)
	}
	const margin = 256 // the server's template around the messages
	return max(a.MaxTokens, min(2*a.MaxTokens, 65536, a.ContextWindow-prompt-margin))
}

// estimatePromptTokens approximates the token size of a request as characters
// divided by four over message contents plus serialized tool definitions.
func estimatePromptTokens(messages []client.ChatMessage, defs []client.Tool) int {
	chars := 0
	for _, m := range messages {
		chars += len(m.Content) + max(len(m.Reasoning), len(m.ReasoningContent))
		for _, tc := range m.ToolCalls {
			chars += len(tc.Function.Arguments)
		}
	}
	for _, d := range defs {
		if b, err := json.Marshal(d); err == nil {
			chars += len(b)
		}
	}
	return chars / 4
}

// fallbackPlainText makes one final request with tools stripped, asking the
// model to answer in plain text. It is the honest-failure fallback used when
// the model keeps producing unusable tool calls: the run still ends coded
// (FailureRetriesExhausted), but the user gets whatever answer the model can
// give without acting.
func (a *Agent) fallbackPlainText(ctx context.Context, messages []client.ChatMessage) (string, error) {
	req := append([]client.ChatMessage{}, messages...)
	req = append(req, client.ChatMessage{
		Role:    "user",
		Content: "Your tool calls could not be used. Do not call any tools now: answer the user's original request in plain text, stating what you could determine and what you could not.",
	})
	opts := client.CompletionOptions{MaxTokens: a.MaxTokens, Temperature: a.Temperature, Context: ctx}

	if a.Stream {
		res, err := a.Client.ChatCompletionStreamWithOptions(req, opts, func(s string) {
			a.emit(Event{Kind: EventToken, Token: s})
		})
		if err != nil {
			return "", err
		}
		a.addUsage(res.Usage)
		return res.Content, nil
	}
	resp, err := a.Client.ChatCompletionWithOptions(req, opts)
	if err != nil {
		return "", err
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("model returned no choices")
	}
	content := resp.Choices[0].Message.Content
	if strings.TrimSpace(content) != "" {
		a.emit(Event{Kind: EventToken, Token: content})
	}
	return content, nil
}
