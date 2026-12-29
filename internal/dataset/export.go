// Package dataset turns saved LlamaTerm conversations into a fine-tuning
// file in the OpenAI chat JSONL format: one {"messages":[...]} object per
// line, one line per user turn that ended well.
package dataset

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

const (
	// defaultMaxBytes is the per-example size limit when Options.MaxBytes is 0.
	defaultMaxBytes = 64 * 1024
	// minAnswerRunes is the minimum number of characters in the final
	// assistant answer for a turn to be exported.
	minAnswerRunes = 20
	// redaction replaces every secret found in an example.
	redaction = "[redacted]"

	declinedPrefix = "The user declined this call"
	blockedPrefix  = "This call was blocked by a rule"
)

// Options configures an Export run.
type Options struct {
	// KeepTools keeps tool results and assistant tool calls in the output.
	// When false, tool messages and assistant messages that only carry tool
	// calls are dropped, and assistant messages with both keep their text
	// only. When true, a tool call without its result skips the turn as
	// short.
	KeepTools bool
	// MaxBytes caps the size of one example as written (the JSON line
	// including its trailing newline). Zero means 64 KiB.
	MaxBytes int
	// Strip is applied to the text of every user message before it is
	// written. It may be nil.
	Strip func(string) string
}

// Report summarises what Export wrote.
type Report struct {
	Conversations   int // conversations passed to Export
	Examples        int // lines written
	SkippedShort    int // turns whose final answer is under 20 characters, or whose tool call lacks its result
	SkippedDeclined int // turns containing a declined or blocked tool call
	SkippedLarge    int // examples that exceeded MaxBytes even without earlier turns
	Duplicates      int // examples identical to one already written
	Redactions      int // secrets replaced by [redacted] in the written examples
}

// example is one line of the output file.
type example struct {
	Messages []wireMessage `json:"messages"`
}

// wireMessage is the JSON shape of one message in the output file. It
// mirrors client.ChatMessage's fields and their order but is marshaled
// directly here, because client.ChatMessage.MarshalJSON escapes HTML
// characters and would defeat SetEscapeHTML(false).
type wireMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []wireCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type wireCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// toWire converts example messages to their wire form. Every message has
// plain string content at this point: filterSegment collapses multimodal
// parts before encoding.
func toWire(msgs []client.ChatMessage) []wireMessage {
	out := make([]wireMessage, len(msgs))
	for i, m := range msgs {
		wm := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID, Name: m.Name}
		if len(m.ToolCalls) > 0 {
			wm.ToolCalls = make([]wireCall, len(m.ToolCalls))
			for j, tc := range m.ToolCalls {
				wm.ToolCalls[j] = wireCall{
					ID:       tc.ID,
					Type:     tc.Type,
					Function: wireFunction{Name: tc.Function.Name, Arguments: tc.Function.Arguments},
				}
			}
		}
		out[i] = wm
	}
	return out
}

// turnSpan is the range of one user turn in a conversation: from its user
// message up to (excluding) the next user message.
type turnSpan struct{ start, end int }

// segment is a run of already-filtered example messages plus the number of
// redactions made while filtering it.
type segment struct {
	msgs []client.ChatMessage
	reds int
}

// Export writes one JSONL line per user turn that ended well to w and
// reports what it did. A turn ends well when its last message is an
// assistant message with non-empty content and no tool calls. The example
// for a turn is the system message (if any) plus everything up to and
// including that turn's final assistant answer, except turns whose tool
// calls were declined or blocked and turns without a proper end: those are left
// out of the history too. Exact duplicates are written once. The
// input conversations are not modified.
func Export(w io.Writer, conversations [][]client.ChatMessage, o Options) (Report, error) {
	maxBytes := o.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	var rep Report
	seen := make(map[string]struct{})
	for _, conv := range conversations {
		rep.Conversations++
		if err := exportConversation(w, conv, o, maxBytes, seen, &rep); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

func exportConversation(w io.Writer, conv []client.ChatMessage, o Options, maxBytes int, seen map[string]struct{}, rep *Report) error {
	sysIdx, turns := splitConversation(conv)
	firstUser := 0
	if len(turns) > 0 {
		firstUser = turns[0].start
	}
	var headMsgs []client.ChatMessage
	if sysIdx >= 0 {
		headMsgs = append(headMsgs, conv[sysIdx])
	}
	headMsgs = append(headMsgs, leadingMessages(conv, sysIdx, firstUser)...)
	head, headReds := filterSegment(o, headMsgs)

	turnSegs := make([]segment, len(turns))
	declined := make([]bool, len(turns))
	usable := make([]bool, len(turns)) // may stand in the history of later turns
	spans := make([][]client.ChatMessage, len(turns))
	for t, sp := range turns {
		spans[t] = spanMessages(conv, sp, sysIdx)
		declined[t] = turnDeclined(spans[t])
		msgs, reds := filterSegment(o, spans[t])
		turnSegs[t] = segment{msgs: msgs, reds: reds}
		usable[t] = !declined[t] && endsWell(spans[t]) && (!o.KeepTools || !hasDanglingToolCalls(msgs))
	}

	for t := range turns {
		span := spans[t]
		if declined[t] {
			rep.SkippedDeclined++
			continue
		}
		if !endsWell(span) {
			continue
		}
		if utf8.RuneCountInString(span[len(span)-1].Content) < minAnswerRunes {
			rep.SkippedShort++
			continue
		}

		if !usable[t] {
			rep.SkippedShort++
			continue
		}

		segs := []segment{{head, headReds}}
		for p := 0; p < t; p++ {
			if usable[p] {
				segs = append(segs, turnSegs[p])
			}
		}
		segs = append(segs, turnSegs[t])

		line, kept, ok := encodeFitting(segs, maxBytes)
		if !ok {
			rep.SkippedLarge++
			continue
		}
		key := string(line)
		if _, dup := seen[key]; dup {
			rep.Duplicates++
			continue
		}
		seen[key] = struct{}{}
		if _, err := w.Write(line); err != nil {
			return err
		}
		rep.Examples++
		rep.Redactions += sumRedactions(kept)
	}
	return nil
}

// splitConversation locates the first system message and the user turns of
// conv.
func splitConversation(conv []client.ChatMessage) (sysIdx int, turns []turnSpan) {
	sysIdx = -1
	for i, m := range conv {
		if m.Role == "system" {
			sysIdx = i
			break
		}
	}
	for i, m := range conv {
		if m.Role != "user" {
			continue
		}
		end := len(conv)
		for j := i + 1; j < len(conv); j++ {
			if conv[j].Role == "user" {
				end = j
				break
			}
		}
		turns = append(turns, turnSpan{start: i, end: end})
	}
	return sysIdx, turns
}

// spanMessages returns the messages of one turn span, without the system
// message if it falls inside the span (it belongs to the head instead).
func spanMessages(conv []client.ChatMessage, sp turnSpan, sysIdx int) []client.ChatMessage {
	if sysIdx < sp.start || sysIdx >= sp.end {
		return conv[sp.start:sp.end]
	}
	msgs := make([]client.ChatMessage, 0, sp.end-sp.start-1)
	for i := sp.start; i < sp.end; i++ {
		if i != sysIdx {
			msgs = append(msgs, conv[i])
		}
	}
	return msgs
}

// leadingMessages returns the messages before the first user turn, without
// the system message (at sysIdx when >= 0).
func leadingMessages(conv []client.ChatMessage, sysIdx, firstUser int) []client.ChatMessage {
	if firstUser == 0 {
		return nil
	}
	msgs := make([]client.ChatMessage, 0, firstUser)
	for i := 0; i < firstUser; i++ {
		if i == sysIdx {
			continue
		}
		msgs = append(msgs, conv[i])
	}
	return msgs
}

// filterSegment converts raw messages into example messages: multimodal
// parts collapse to their text (images are dropped), Strip is applied to
// user text, secrets are redacted in content and tool arguments, and unless
// KeepTools, tool messages and assistant tool calls are dropped (assistant
// messages with both keep their text only). It returns the kept messages and
// the number of redactions made. The input is not modified.
func filterSegment(o Options, msgs []client.ChatMessage) ([]client.ChatMessage, int) {
	out := make([]client.ChatMessage, 0, len(msgs))
	total := 0
	for _, m := range msgs {
		c := m
		reds := 0
		if len(m.Parts) > 0 {
			c.Parts = nil
			c.Content = partsText(m.Parts)
		}
		var n int
		if m.Role == "user" {
			if o.Strip != nil {
				c.Content = o.Strip(c.Content)
			}
			c.Content, n = redact(c.Content)
		} else {
			if m.Role == "tool" && !o.KeepTools {
				continue
			}
			if m.Role == "assistant" && len(m.ToolCalls) > 0 {
				if o.KeepTools {
					calls, cn := redactToolCalls(m.ToolCalls)
					c.ToolCalls = calls
					n += cn
				} else {
					c.ToolCalls = nil
					if strings.TrimSpace(c.Content) == "" {
						continue
					}
				}
			}
			text, r := redact(c.Content)
			c.Content = text
			n += r
		}
		reds = n
		out = append(out, c)
		total += reds
	}
	return out, total
}

// partsText joins the text parts of a multimodal message the same way
// client.ChatMessage.UnmarshalJSON builds Content.
func partsText(parts []client.ContentPart) string {
	var texts []string
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// redactToolCalls copies calls and redacts secrets in their JSON arguments.
func redactToolCalls(calls []client.ToolCall) ([]client.ToolCall, int) {
	out := make([]client.ToolCall, len(calls))
	n := 0
	for i, tc := range calls {
		out[i] = tc
		args, c := redactJSONArguments(tc.Function.Arguments)
		out[i].Function.Arguments = args
		n += c
	}
	return out, n
}

// turnDeclined reports whether any tool result in the turn was a declined
// or blocked tool call.
func turnDeclined(span []client.ChatMessage) bool {
	for _, m := range span {
		if m.Role != "tool" {
			continue
		}
		if strings.HasPrefix(m.Content, declinedPrefix) || strings.HasPrefix(m.Content, blockedPrefix) {
			return true
		}
	}
	return false
}

// endsWell reports whether the turn's last message is an assistant message
// with non-empty content and no tool calls.
func endsWell(span []client.ChatMessage) bool {
	if len(span) == 0 {
		return false
	}
	last := span[len(span)-1]
	return last.Role == "assistant" && strings.TrimSpace(last.Content) != "" && len(last.ToolCalls) == 0
}

// hasDanglingToolCalls reports whether some assistant tool call in msgs has
// no matching tool result after it.
func hasDanglingToolCalls(msgs []client.ChatMessage) bool {
	pending := make(map[string]struct{})
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			for _, tc := range m.ToolCalls {
				pending[tc.ID] = struct{}{}
			}
		case "tool":
			delete(pending, m.ToolCallID)
		}
	}
	return len(pending) > 0
}

// flatten concatenates the messages of segs.
func flatten(segs []segment) []client.ChatMessage {
	n := 0
	for _, s := range segs {
		n += len(s.msgs)
	}
	out := make([]client.ChatMessage, 0, n)
	for _, s := range segs {
		out = append(out, s.msgs...)
	}
	return out
}

// sumRedactions adds up the redaction counts of segs.
func sumRedactions(segs []segment) int {
	n := 0
	for _, s := range segs {
		n += s.reds
	}
	return n
}

// encodeFitting encodes the example as one JSON line, dropping the oldest
// earlier turns until it fits maxBytes. The head (system message and leading
// messages) and the current turn are never dropped. It returns the line, the
// segments that survived, and whether the example fits even with no earlier
// turns.
func encodeFitting(segs []segment, maxBytes int) ([]byte, []segment, bool) {
	for {
		line, err := encodeExample(flatten(segs))
		if err != nil {
			return nil, nil, false
		}
		if len(line) <= maxBytes || len(segs) <= 2 {
			return line, segs, len(line) <= maxBytes
		}
		segs = append(segs[:1], segs[2:]...)
	}
}

// encodeExample marshals one example as a compact JSON line ending with \n,
// without escaping HTML characters.
func encodeExample(msgs []client.ChatMessage) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(example{Messages: toWire(msgs)}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
