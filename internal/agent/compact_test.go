package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// sentMessages decodes the messages of one captured request body.
func sentMessages(t *testing.T, body string) []client.ChatMessage {
	t.Helper()
	var req struct {
		Messages []client.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	return req.Messages
}

// checkPairs fails when a tool result has no matching call before it, or a
// call has no result after it: servers reject such a history.
func checkPairs(t *testing.T, msgs []client.ChatMessage) {
	t.Helper()
	open := map[string]bool{}
	for i, m := range msgs {
		if m.Role == "tool" {
			if !open[m.ToolCallID] {
				t.Errorf("message %d answers unknown call %q", i, m.ToolCallID)
			}
			delete(open, m.ToolCallID)
			continue
		}
		if len(open) > 0 {
			t.Errorf("calls %v unanswered before message %d", open, i)
		}
		for _, tc := range m.ToolCalls {
			open[tc.ID] = true
		}
	}
	if len(open) > 0 {
		t.Errorf("calls %v never answered", open)
	}
}

// toolHistory is one task followed by n rounds of two calls each, every
// result size bytes long.
func toolHistory(n, size int) []client.ChatMessage {
	msgs := []client.ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "THE-TASK"}}
	for i := 0; i < n; i++ {
		a, b := fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i)
		call := func(id string) client.ToolCall {
			return client.ToolCall{ID: id, Type: "function", Function: client.FunctionCall{Name: "read_file", Arguments: `{"path":"` + id + `"}`}}
		}
		msgs = append(msgs, client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call(a), call(b)}})
		for _, id := range []string{a, b} {
			msgs = append(msgs, client.ChatMessage{Role: "tool", ToolCallID: id, Name: "read_file", Content: "HEAD-" + id + strings.Repeat("x", size) + "TAIL-" + id})
		}
	}
	return msgs
}

// bareAgent has no tools, so only the messages count toward the window,
// and runs in an empty folder, so no AGENTS.md is added to the system prompt.
func bareAgent(t *testing.T, url string, window int) (*Agent, *[]Event) {
	t.Helper()
	t.Chdir(t.TempDir())
	a, _ := newAgent(t, url)
	a.Registry = a.Registry.Filter(nil)
	a.ContextWindow = window
	var events []Event
	a.Emit = func(e Event) { events = append(events, e) }
	return a, &events
}

func compactions(events []Event) []Event {
	var out []Event
	for _, e := range events {
		if e.Kind == EventCompacted {
			out = append(out, e)
		}
	}
	return out
}

func TestCompactShortensOldToolOutputFirst(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{finalResp("done")})
	defer srv.Close()
	a, events := bareAgent(t, srv.URL, 8000)
	hist := toolHistory(4, 6000) // about 12000 tokens
	if _, _, err := a.RunTurn(context.Background(), hist); err != nil {
		t.Fatal(err)
	}
	if len(bodies()) != 1 {
		t.Fatalf("%d requests, want 1: shortening needs no model call", len(bodies()))
	}
	sent := sentMessages(t, bodies()[0])
	checkPairs(t, sent)
	if len(sent) != len(hist) {
		t.Errorf("%d messages sent, want all %d", len(sent), len(hist))
	}
	old, last := sent[3].Content, sent[len(sent)-1].Content
	if len(old) > 3000 || !strings.HasPrefix(old, "HEAD-a0") || !strings.HasSuffix(old, "TAIL-a0") || !strings.Contains(old, "omitted") {
		t.Errorf("old result: %d bytes, want its head and tail with a note between", len(old))
	}
	if len(last) < 6000 {
		t.Error("the newest result was shortened")
	}
	ev := compactions(*events)
	if len(ev) != 1 || ev[0].TokensBefore <= ev[0].TokensAfter || ev[0].TokensAfter <= 0 {
		t.Errorf("compaction events = %+v", ev)
	}
	if len(hist[3].Content) < 6000 {
		t.Error("the caller's own history was changed in place")
	}
}

func TestCompactSummarizesWhenShorteningIsNotEnough(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{finalResp("SUMMARY-MARK"), finalResp("done")})
	defer srv.Close()
	a, events := bareAgent(t, srv.URL, 2000)
	hist := toolHistory(12, 300)
	for i := range hist {
		if hist[i].Role == "assistant" {
			hist[i].Content = strings.Repeat("thinking ", 60)
		}
	}
	msgs, _, err := a.RunTurn(context.Background(), hist)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies()) != 2 {
		t.Fatalf("%d requests, want summary + answer", len(bodies()))
	}
	sent := sentMessages(t, bodies()[1])
	checkPairs(t, sent)
	all := bodies()[1]
	if !strings.HasPrefix(sent[0].Content, "sys\n") || !strings.Contains(all, "THE-TASK") || !strings.Contains(all, "SUMMARY-MARK") {
		t.Error("the system prompt, the user's task and the summary must all be sent")
	}
	if est := estimatePromptTokens(sent, nil); est > 1500 {
		t.Errorf("still about %d tokens for a 2000 window", est)
	}
	if est := estimatePromptTokens(sentMessages(t, bodies()[0]), nil); est > 2000 {
		t.Errorf("the summary request itself is about %d tokens, over the window", est)
	}
	if len(compactions(*events)) != 1 {
		t.Errorf("events = %+v", compactions(*events))
	}
	if len(msgs) != len(sent)+1 {
		t.Errorf("RunTurn returned %d messages, want the compacted history plus the reply (%d)", len(msgs), len(sent)+1)
	}
}

func TestCompactLeavesHistoryAloneWhenItFitsOrTheWindowIsUnknown(t *testing.T) {
	for name, window := range map[string]int{"unknown": 0, "fits": 100000} {
		t.Run(name, func(t *testing.T) {
			srv, bodies := bodyCaptureServer(t, []string{finalResp("done")})
			defer srv.Close()
			a, events := bareAgent(t, srv.URL, window)
			hist := toolHistory(4, 6000)
			if _, _, err := a.RunTurn(context.Background(), hist); err != nil {
				t.Fatal(err)
			}
			if got := sentMessages(t, bodies()[0]); len(got[3].Content) < 6000 || len(compactions(*events)) != 0 {
				t.Error("the history was compacted")
			}
		})
	}
}

func TestCompactKeepsGoingWhenTheSummaryFails(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(finalResp("done")))
	}))
	defer srv.Close()
	a, _ := bareAgent(t, srv.URL, 2000)
	hist := toolHistory(12, 300)
	for i := range hist {
		if hist[i].Role == "assistant" {
			hist[i].Content = strings.Repeat("thinking ", 60)
		}
	}
	if _, out, err := a.RunTurn(context.Background(), hist); err != nil || out != "done" || n != 2 {
		t.Errorf("out %q, err %v, %d requests; want done after one failed summary", out, err, n)
	}
}

func TestOutputLimitIsReportedAsSuchAndNotCompacted(t *testing.T) {
	const cut = `{"choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"long ans"}}],"usage":{"prompt_tokens":50,"completion_tokens":256,"total_tokens":306}}`
	srv, bodies := bodyCaptureServer(t, []string{cut})
	defer srv.Close()
	a, events := bareAgent(t, srv.URL, 0)
	a.MaxTokens = 256
	_, _, err := a.RunTurn(context.Background(), longHistory())
	var fe *FailureError
	if !errors.As(err, &fe) || fe.Code != FailureTruncatedContext {
		t.Fatalf("err = %v, want truncated_context", err)
	}
	if !strings.Contains(fe.Msg, "max_tokens") || !strings.Contains(fe.Msg, "256") {
		t.Errorf("message %q must name max_tokens and its value", fe.Msg)
	}
	if len(bodies()) != 1 || len(compactions(*events)) != 0 {
		t.Errorf("%d requests, want 1: compacting cannot help here", len(bodies()))
	}
}

func TestStreamedUsageIsCounted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":2,\"total_tokens\":13}}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	a, _ := bareAgent(t, srv.URL, 0)
	a.Stream = true
	if _, _, err := a.RunTurn(context.Background(), longHistory()); err != nil {
		t.Fatal(err)
	}
	if a.Metrics.PromptTokens != 11 || a.Metrics.CompletionTokens != 2 || a.Metrics.TotalTokens != 13 {
		t.Errorf("metrics = %+v", a.Metrics)
	}
}
