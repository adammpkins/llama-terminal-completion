package agent

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// summaryTokens limits the answer to the summary request. Models that think
// first need much more than the 400 words they are asked for.
const summaryTokens = 4096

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

// dropReasoning returns a copy of messages in which those before the index to
// no longer carry what the model thought.
func dropReasoning(messages []client.ChatMessage, to int) []client.ChatMessage {
	return append(client.WithoutReasoning(messages[:to]), messages[to:]...)
}

// compactOnce proactively shrinks messages so the next request fits the known
// context window. In this order, stopping when it is enough: leave out what the
// model thought in earlier rounds, shorten old tool results, shorten the newest ones too (a single huge file must not end the
// run), summarize the middle. If the summary fails it keeps what shortening
// achieved. It emits one EventCompacted when the result is smaller.
func (a *Agent) compactOnce(ctx context.Context, messages []client.ChatMessage, defs []client.Tool) ([]client.ChatMessage, bool) {
	limit := a.compactLimit()
	before := a.estimate(messages, defs)
	fits := func(m []client.ChatMessage, max int) bool { return a.estimate(m, defs) <= max }

	// Go some way below the limit, or the next round would be over it again
	// and every round would invalidate the server's prompt cache.
	newest := newestRoundStart(messages)
	out := shortenResults(dropReasoning(messages, newest), 0, newest, 1500, func(m []client.ChatMessage) bool { return fits(m, limit*2/3) })
	if !fits(out, limit) {
		out = shortenNewestRound(out, limit*4/2)
	}
	if !fits(out, limit) {
		if compacted, ok := a.compactHistory(ctx, out); ok {
			out = compacted
		}
	}
	after := a.estimate(out, defs)
	if after >= before {
		return messages, false
	}
	a.emit(Event{Kind: EventCompacted, TokensBefore: before, TokensAfter: after})
	return out, true
}

// compactAfterOverflow shrinks messages after the server refused or cut the
// prompt. The estimate said it would fit, so it is not consulted: all thinking
// goes, every long tool result is shortened and the middle summarized.
func (a *Agent) compactAfterOverflow(ctx context.Context, messages []client.ChatMessage, defs []client.Tool) ([]client.ChatMessage, bool) {
	before := a.estimate(messages, defs)
	never := func([]client.ChatMessage) bool { return false }
	out := shortenResults(dropReasoning(messages, len(messages)), 0, newestRoundStart(messages), 1500, never)
	out = shortenNewestRound(out, 12000)
	if compacted, ok := a.compactHistory(ctx, out); ok {
		out = compacted
	} else if a.estimate(out, defs) >= before {
		return messages, false
	}
	a.emit(Event{Kind: EventCompacted, TokensBefore: before, TokensAfter: a.estimate(out, defs)})
	return out, true
}

// shortenResults returns a copy of messages in which the tool results between
// from and to are cut to about keep bytes, oldest first, until enough says so.
// The caller's messages are never changed.
func shortenResults(messages []client.ChatMessage, from, to, keep int, enough func([]client.ChatMessage) bool) []client.ChatMessage {
	out := append([]client.ChatMessage(nil), messages...)
	for i := from; i < to && !enough(out); i++ {
		// The margin leaves already shortened results alone.
		if out[i].Role == "tool" && len(out[i].Content) > keep+500 {
			out[i].Content = trimMiddle(out[i].Content, keep*2/3, keep/3)
		}
	}
	return out
}

// shortenNewestRound cuts the results of the newest round so that together
// they take about budget bytes at most, but keeps 1500 bytes of each.
func shortenNewestRound(messages []client.ChatMessage, budget int) []client.ChatMessage {
	from, n := newestRoundStart(messages), 0
	for _, m := range messages[from:] {
		if m.Role == "tool" {
			n++
		}
	}
	if n == 0 {
		return messages
	}
	keep := max(budget/n, 1500)
	return shortenResults(messages, from, len(messages), keep, func([]client.ChatMessage) bool { return false })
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
		if messages[i].Role == "user" && messages[i].Content != continueNudge && !strings.HasPrefix(messages[i].Content, summaryPrefix) {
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
		prompt += "The current task (kept verbatim in the conversation, not part of this segment):\n" + cutMiddle(messages[keptUser].Content, 4000) + "\n\n"
	}
	prompt += "Segment:\n" + transcriptStr

	maxTok := a.MaxTokens
	if a.ContextWindow > 0 {
		maxTok = a.ContextWindow * 20 / 100
		if maxTok > summaryTokens {
			maxTok = summaryTokens
		}
	}

	start := time.Now()
	resp, err := a.Client.ChatCompletionWithOptions([]client.ChatMessage{
		{Role: "system", Content: "You faithfully summarize conversations."},
		{Role: "user", Content: prompt},
	}, client.CompletionOptions{MaxTokens: maxTok, Temperature: a.Temperature, Context: ctx})
	if err != nil || len(resp.Choices) == 0 {
		return nil, false
	}
	// Count the summary call in the task metrics like any other request.
	a.addUsage(resp.Usage)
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
	return a.estimate(probe, nil) <= a.compactLimit()
}

// appendTranscript renders one message for the summarizer's transcript,
// cutting oversized content so a single huge result cannot blow the summary
// request itself.
func appendTranscript(b *strings.Builder, m client.ChatMessage) {
	if m.Role == "tool" {
		_, _ = fmt.Fprintf(b, "tool_result(%s): %s\n", m.Name, truncateTo(m.Content, 2000))
		return
	}
	text := truncateTo(m.Content, 2000)
	if m.Role == "user" {
		// Context such as a repository map comes first, the request last.
		text = cutMiddle(m.Content, 2000)
	}
	_, _ = fmt.Fprintf(b, "%s: %s\n", m.Role, text)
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
	hs, ts := cutHead(s, head), cutTail(s, tail)
	return hs + fmt.Sprintf("\n... [%d bytes omitted to save context] ...\n", len(s)-len(hs)-len(ts)) + ts
}

// truncateTo cuts s to at most n bytes on a rune boundary, marking the cut.
func truncateTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return cutHead(s, n) + "…"
}

// cutHead returns at most the first n bytes of s, ending on a rune boundary.
func cutHead(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cutTail returns at most the last n bytes of s, starting on a rune boundary.
func cutTail(s string, n int) string {
	if n >= len(s) {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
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
	return cutHead(s, half) + marker + cutTail(s, budget-half)
}

// estimate is estimatePromptTokens corrected by how far that was off for the
// last request the server counted: code and other languages take many more
// tokens than prose.
func (a *Agent) estimate(messages []client.ChatMessage, defs []client.Tool) int {
	est := estimatePromptTokens(messages, defs)
	if a.tokenScale > 0 {
		return int(float64(est) * a.tokenScale)
	}
	return est
}

// calibrate learns tokenScale from the prompt size the server reported.
func (a *Agent) calibrate(usage client.Usage, messages []client.ChatMessage, defs []client.Tool) {
	if rough := estimatePromptTokens(messages, defs); usage.PromptTokens > 0 && rough > 200 {
		a.tokenScale = min(max(float64(usage.PromptTokens)/float64(rough), 0.5), 4)
	}
}

// statedWindow finds the window in errors such as "This model's maximum
// context length is 32768 tokens" (OpenAI, vLLM).
var statedWindow = regexp.MustCompile(`(?i)maximum context length\D{1,6}(\d+)`)

// contextOverflow reports whether the server refused the request because the
// prompt does not fit, and remembers the window when the message names it.
func (a *Agent) contextOverflow(err error) bool {
	msg := strings.ToLower(err.Error())
	if m := statedWindow.FindStringSubmatch(msg); m != nil {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
			a.ContextWindow = n
		}
		return true
	}
	for _, sign := range []string{"context_length_exceeded", "maximum context length", "context length exceeded", "exceeds the available context size", "exceed_context_size"} {
		if strings.Contains(msg, sign) {
			return true
		}
	}
	return false
}
