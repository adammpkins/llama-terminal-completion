package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// summaryPrefix marks the message that carries a compactHistory summary, so a
// later compaction never mistakes it for the user's newest real request.
const summaryPrefix = "[Summary of earlier conversation]\n"

// compactLimit is the estimated prompt size (in tokens) at or below which the
// agent sends a request unchanged: 75% of the known context window, lowered
// to ContextWindow-MaxTokens when that leaves less room for the answer, but
// never below 25% of the window (below that even an empty answer would not
// fit).
func (a *Agent) compactLimit() int {
	limit := a.ContextWindow * 75 / 100
	if room := a.ContextWindow - a.MaxTokens; room < limit {
		limit = room
	}
	if floor := a.ContextWindow * 25 / 100; limit < floor {
		limit = floor
	}
	return limit
}

// newestRoundStart returns the index of the last assistant message carrying
// tool calls — the start of the newest round, whose results follow it — or
// len(messages) when there is none. That round is never shortened or
// summarized away: it is the work in flight.
func newestRoundStart(messages []client.ChatMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "assistant" && len(messages[i].ToolCalls) > 0 {
			return i
		}
	}
	return len(messages)
}

// compactOnce proactively shrinks messages so the next request fits the known
// context window. est is the caller's estimate of messages, already over the
// limit. It first shortens oversized tool results oldest-first, then
// summarizes the middle if that is not enough; if the summary fails it keeps
// whatever the shortening achieved. It emits one EventCompacted for the whole
// step when the result is smaller and returns it.
func (a *Agent) compactOnce(ctx context.Context, messages []client.ChatMessage, defs []client.Tool, est int) ([]client.ChatMessage, bool) {
	limit := a.compactLimit()
	before := est

	// Shorten on a copy: the caller's history must stay untouched.
	shortened := make([]client.ChatMessage, len(messages))
	copy(shortened, messages)
	protected := newestRoundStart(messages)
	estAfter := est
	for i := 0; i < protected && estAfter > limit; i++ {
		if shortened[i].Role != "tool" || len(shortened[i].Content) <= 2000 {
			continue
		}
		shortened[i].Content = trimMiddle(shortened[i].Content, 1000, 500)
		estAfter = estimatePromptTokens(shortened, defs)
	}
	if estAfter > limit {
		if compacted, ok := a.compactHistory(ctx, shortened); ok {
			shortened = compacted
			estAfter = estimatePromptTokens(compacted, defs)
		}
	}
	if estAfter >= before {
		return messages, false
	}
	a.emit(Event{Kind: EventCompacted, TokensBefore: before, TokensAfter: estAfter})
	return shortened, true
}

// compactHistory summarizes the middle of the conversation so the loop can
// retry inside the model's context window. It keeps the leading system
// message(s) and a recent tail chosen at a safe boundary: a tool result never
// loses its call and a call never loses its results. The newest real user
// message survives verbatim; when it lies in the summarized part it is
// hoisted right after the system messages (left out of the transcript, which
// is told the task separately). It counts the summary call in a.Metrics and
// returns false when there is nothing safe to compact, the context is
// cancelled, or the summarizer failed.
func (a *Agent) compactHistory(ctx context.Context, messages []client.ChatMessage) ([]client.ChatMessage, bool) {
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	head := 0
	for head < len(messages) && messages[head].Role == "system" {
		head++
	}
	// The newest real user message must survive verbatim.
	keptUser := -1
	for i := len(messages) - 1; i >= head; i-- {
		if messages[i].Role == "user" && !strings.HasPrefix(messages[i].Content, summaryPrefix) {
			keptUser = i
			break
		}
	}
	tailStart := len(messages) - 4
	if tailStart < head {
		tailStart = head
	}
	alignTailStart(&tailStart, messages, head)
	// When the window is known, system + kept user message + tail must fit
	// alone; otherwise move the tail start forward, always keeping the newest
	// round.
	if a.ContextWindow > 0 {
		newest := newestRoundStart(messages)
		for tailStart < newest && !tailFits(a, messages, head, keptUser, tailStart) {
			tailStart++
			alignTailStart(&tailStart, messages, head)
		}
		if tailStart > newest {
			tailStart = newest
		}
	}
	middle := messages[head:tailStart]
	if len(middle) < 2 {
		return nil, false
	}
	hoist := keptUser >= head && keptUser < tailStart

	var transcript strings.Builder
	for i, m := range middle {
		if hoist && head+i == keptUser {
			continue
		}
		appendTranscript(&transcript, m)
	}
	transcriptStr := transcript.String()
	if a.ContextWindow > 0 {
		// 4 bytes per estimated token.
		transcriptStr = cutMiddle(transcriptStr, a.ContextWindow*60/100*4)
	}

	prompt := "Summarize the following conversation segment in at most 400 words. Preserve the user's goal, decisions made, files changed, commands run and their results, and what is left to do.\n\n"
	if hoist {
		prompt += "The current task (kept verbatim in the conversation, not part of this segment):\n" + messages[keptUser].Content + "\n\n"
	}
	prompt += "Segment:\n" + transcriptStr

	maxTok := a.MaxTokens
	if a.ContextWindow > 0 {
		maxTok = a.ContextWindow * 20 / 100
		if maxTok > 1024 {
			maxTok = 1024
		}
	}

	start := time.Now()
	resp, err := a.Client.ChatCompletionWithOptions([]client.ChatMessage{
		{Role: "system", Content: "You faithfully summarize conversations."},
		{Role: "user", Content: prompt},
	}, client.CompletionOptions{MaxTokens: maxTok, Temperature: a.Temperature})
	if err != nil || len(resp.Choices) == 0 {
		return nil, false
	}
	// Count the summary call in the task metrics like any other request.
	a.Metrics.PromptTokens += resp.Usage.PromptTokens
	a.Metrics.CompletionTokens += resp.Usage.CompletionTokens
	a.Metrics.TotalTokens += resp.Usage.TotalTokens
	elapsedMs := time.Since(start).Milliseconds()
	if elapsedMs == 0 {
		elapsedMs = 1
	}
	a.Metrics.DurationMs += elapsedMs

	summary := strings.TrimSpace(resp.Choices[0].Message.Content)
	if a.ContextWindow > 0 {
		summary = truncateTo(summary, a.ContextWindow*20/100*4)
	}
	if summary == "" {
		return nil, false
	}

	compacted := make([]client.ChatMessage, 0, head+2+len(messages)-tailStart)
	compacted = append(compacted, messages[:head]...)
	if hoist {
		compacted = append(compacted, messages[keptUser])
	}
	compacted = append(compacted, client.ChatMessage{
		Role:    "user",
		Content: summaryPrefix + summary,
	})
	compacted = append(compacted, messages[tailStart:]...)
	return compacted, true
}

// alignTailStart moves tailStart forward to a safe boundary: the tail must not
// begin with an orphaned tool result, and the summarized part must not end
// with an assistant message whose tool calls would be answered in the tail.
func alignTailStart(tailStart *int, messages []client.ChatMessage, head int) {
	for *tailStart < len(messages) && messages[*tailStart].Role == "tool" {
		*tailStart++
	}
	if *tailStart > head && *tailStart < len(messages) &&
		messages[*tailStart-1].Role == "assistant" && len(messages[*tailStart-1].ToolCalls) > 0 {
		*tailStart++
	}
}

// tailFits reports whether the system messages, the kept user message (when it
// is not already in the tail) and the tail alone stay under the compaction
// limit.
func tailFits(a *Agent, messages []client.ChatMessage, head, keptUser, tailStart int) bool {
	probe := make([]client.ChatMessage, 0, head+1+len(messages)-tailStart)
	probe = append(probe, messages[:head]...)
	if keptUser >= head && keptUser < tailStart {
		probe = append(probe, messages[keptUser])
	}
	probe = append(probe, messages[tailStart:]...)
	return estimatePromptTokens(probe, nil) <= a.compactLimit()
}

// appendTranscript renders one message for the summarizer's transcript,
// cutting oversized content so a single huge result cannot blow the summary
// request itself.
func appendTranscript(b *strings.Builder, m client.ChatMessage) {
	if m.Role == "tool" {
		_, _ = fmt.Fprintf(b, "tool_result(%s): %s\n", m.Name, truncateTo(m.Content, 2000))
		return
	}
	_, _ = fmt.Fprintf(b, "%s: %s\n", m.Role, truncateTo(m.Content, 2000))
	for _, tc := range m.ToolCalls {
		_, _ = fmt.Fprintf(b, "%s -> tool_call %s(%s)\n", m.Role, tc.Function.Name, truncateTo(tc.Function.Arguments, 2000))
	}
}

// trimMiddle keeps the first head and last tail bytes of s (splitting on rune
// boundaries) with a note between, so an oversized tool result stays
// recognizable without eating the context window.
func trimMiddle(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}
	hs := s[:head]
	for len(hs) > 0 && !utf8.RuneStart(hs[len(hs)-1]) {
		hs = hs[:len(hs)-1]
	}
	ts := s[len(s)-tail:]
	for len(ts) > 0 && !utf8.RuneStart(ts[0]) {
		ts = ts[1:]
	}
	return hs + fmt.Sprintf("\n... [%d bytes omitted to save context] ...\n", len(s)-len(hs)-len(ts)) + ts
}

// truncateTo cuts s to at most n bytes on a rune boundary, marking the cut.
func truncateTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for len(cut) > 0 && !utf8.RuneStart(cut[len(cut)-1]) {
		cut = cut[:len(cut)-1]
	}
	return cut + "…"
}

// cutMiddle trims a transcript to at most maxBytes, keeping its beginning and
// end and dropping the middle: the oldest and newest context matter most to
// the summary.
func cutMiddle(s string, maxBytes int) string {
	const marker = "\n... [middle of transcript omitted] ...\n"
	if len(s) <= maxBytes {
		return s
	}
	budget := maxBytes - len(marker)
	if budget < 2 {
		return truncateTo(s, maxBytes)
	}
	half := budget / 2
	hs := s[:half]
	for len(hs) > 0 && !utf8.RuneStart(hs[len(hs)-1]) {
		hs = hs[:len(hs)-1]
	}
	ts := s[len(s)-(budget-half):]
	for len(ts) > 0 && !utf8.RuneStart(ts[0]) {
		ts = ts[1:]
	}
	return hs + marker + ts
}
