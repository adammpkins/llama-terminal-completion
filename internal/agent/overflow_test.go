package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

const vllmOverflow = `{"error":{"message":"This model's maximum context length is 9000 tokens. However, you requested 12000 tokens.","type":"BadRequestError"}}`

// overflowServer refuses the first refusals requests with a context-length
// error, then answers from responses.
func overflowServer(t *testing.T, refusals int, responses ...string) (*httptest.Server, *[]string) {
	t.Helper()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) <= refusals {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, vllmOverflow)
			return
		}
		i := min(len(bodies)-refusals, len(responses)) - 1
		_, _ = io.WriteString(w, responses[i])
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies
}

func TestRefusedPromptIsCompactedAndTheWindowLearned(t *testing.T) {
	srv, bodies := overflowServer(t, 1, finalResp("SUMMARY"), finalResp("done"))
	a, events := bareAgent(t, srv.URL, 0)
	_, out, err := a.RunTurn(context.Background(), toolHistory(5, 6000))
	if err != nil || out != "done" {
		t.Fatalf("out %q, err %v", out, err)
	}
	if a.ContextWindow != 9000 {
		t.Errorf("window %d, want 9000 from the error message", a.ContextWindow)
	}
	if len(compactions(*events)) != 1 {
		t.Errorf("%d compaction events, want 1", len(compactions(*events)))
	}
	sent := sentMessages(t, (*bodies)[len(*bodies)-1])
	checkPairs(t, sent)
	if !strings.Contains((*bodies)[len(*bodies)-1], "THE-TASK") {
		t.Error("the task was lost")
	}
}

func TestPromptRefusedTwiceFailsAsTruncated(t *testing.T) {
	srv, _ := overflowServer(t, 99, finalResp("never"))
	a, _ := bareAgent(t, srv.URL, 0)
	var rows []AuditEntry
	a.Audit = func(e AuditEntry) { rows = append(rows, e) }
	_, _, err := a.RunTurn(context.Background(), toolHistory(5, 6000))
	var fe *FailureError
	if !errors.As(err, &fe) || fe.Code != FailureTruncatedContext {
		t.Fatalf("err = %v, want truncated_context", err)
	}
	if len(rows) != 1 || rows[0].Tool != "task_metrics" || rows[0].Decision != "error" {
		t.Errorf("audit rows %+v, want one failed task_metrics row", rows)
	}
}

func TestOneHugeNewestResultDoesNotEndTheRun(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{finalResp("done")})
	defer srv.Close()
	a, _ := bareAgent(t, srv.URL, 8000)
	hist := toolHistory(1, 60000) // two results of about 15000 tokens each
	if _, _, err := a.RunTurn(context.Background(), hist); err != nil {
		t.Fatal(err)
	}
	if len(bodies()) != 1 {
		t.Fatalf("%d requests, want 1", len(bodies()))
	}
	sent := sentMessages(t, bodies()[0])
	checkPairs(t, sent)
	if est := estimatePromptTokens(sent, nil); est > a.compactLimit() {
		t.Errorf("sent about %d tokens, limit %d", est, a.compactLimit())
	}
	if len(sent[3].Content) < 1500 || len(hist[3].Content) < 60000 {
		t.Error("cut too much, or changed the caller's history")
	}
}

func TestEstimateLearnsFromRealUsage(t *testing.T) {
	a := &Agent{}
	msgs := []client.ChatMessage{{Role: "user", Content: strings.Repeat("x", 4000)}}
	if got := a.estimate(msgs, nil); got != 1000 {
		t.Fatalf("uncalibrated estimate %d", got)
	}
	a.calibrate(client.Usage{PromptTokens: 2000}, msgs, nil)
	if got := a.estimate(msgs, nil); got != 2000 {
		t.Errorf("calibrated estimate %d, want 2000", got)
	}
	a.calibrate(client.Usage{}, msgs, nil) // a server that reports nothing
	if got := a.estimate(msgs, nil); got != 2000 {
		t.Errorf("estimate %d after a reply without usage, want 2000", got)
	}
}

func TestWindowFuncIsAskedOnceAfterTheFirstReply(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{toolCallResp("c1", "list_dir", `{"path":"."}`), toolCallResp("c2", "list_dir", `{"path":"./"}`), finalResp("done")})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	asked := 0
	a.WindowFunc = func(context.Context) int {
		asked++
		if len(bodies()) != 1 {
			t.Errorf("asked after %d requests, want 1", len(bodies()))
		}
		return 0
	}
	if _, err := a.Run(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("asked %d times, want 1", asked)
	}
}

func TestAFirstAnswerCutOffIsAskedAgainWithTheRealLimit(t *testing.T) {
	for _, tt := range []struct {
		learned, requests int
		ok                bool
	}{{8192, 2, true}, {4096, 1, false}} {
		srv, bodies := bodyCaptureServer(t, []string{
			`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":900,"completion_tokens":4096,"total_tokens":4996}}`,
			finalResp("whole"),
		})
		a, _ := newAgent(t, srv.URL)
		a.MaxTokens = 4096
		a.WindowFunc = func(context.Context) int {
			a.MaxTokens = tt.learned
			return 32768
		}
		text, err := a.Run(context.Background(), "x")
		if (err == nil) != tt.ok || tt.ok && text != "whole" || len(bodies()) != tt.requests {
			t.Errorf("limit %d: text %q, err %v, %d requests", tt.learned, text, err, len(bodies()))
		}
		srv.Close()
	}
}

func TestAnAnswerCutOffGetsOneMoreTry(t *testing.T) {
	cut := func(n int) string {
		return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":900,"completion_tokens":%d,"total_tokens":%d}}`, n, n+900)
	}
	call := toolCallResp("c1", "list_dir", `{"path":"."}`)
	for _, tt := range []struct {
		name    string
		window  int
		retry   bool
		replies []string
		limits  []int
		ok      bool
	}{
		{"room for twice as much", 32768, true, []string{cut(2000), finalResp("whole")}, []int{2000, 4000}, true},
		{"only what the window has left", 4096, true, []string{cut(2000), finalResp("whole")}, []int{2000, 4096 - 900 - 256}, true},
		{"never less than before", 2500, true, []string{cut(2000), finalResp("whole")}, []int{2000, 2000}, true},
		{"window unknown", 0, true, []string{cut(2000), finalResp("whole")}, []int{2000, 2000}, true},
		{"one more try, not two", 32768, true, []string{cut(2000), cut(4000)}, []int{2000, 4000}, false},
		{"every answer has its own", 32768, true, []string{cut(2000), call, cut(2000), finalResp("whole")}, []int{2000, 4000, 2000, 4000}, true},
		{"a wall of text", 32768, true, []string{strings.Replace(cut(2000), `"content":""`, `"content":"`+strings.Repeat("la ", 2000)+`"`, 1)}, []int{2000}, false},
		{"a limit the user set", 32768, false, []string{cut(2000)}, []int{2000}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, bodies := bodyCaptureServer(t, tt.replies)
			defer srv.Close()
			a, _ := newAgent(t, srv.URL)
			a.MaxTokens, a.ContextWindow, a.RetryCutAnswer = 2000, tt.window, tt.retry
			text, err := a.Run(context.Background(), "x")
			if (err == nil) != tt.ok || tt.ok && text != "whole" {
				t.Errorf("text %q, err %v", text, err)
			}
			var limits []int
			for _, b := range bodies() {
				var req struct {
					MaxTokens int `json:"max_tokens"`
				}
				if err := json.Unmarshal([]byte(b), &req); err != nil {
					t.Fatal(err)
				}
				limits = append(limits, req.MaxTokens)
			}
			if !slices.Equal(limits, tt.limits) {
				t.Errorf("limits %v, want %v", limits, tt.limits)
			}
		})
	}
}

func TestThinkingStaysUntilTheTurnIsOver(t *testing.T) {
	for _, field := range []string{"reasoning", "reasoning_content"} {
		for _, stream := range []bool{false, true} {
			call := strings.Replace(toolCallResp("c1", "list_dir", `{"path":"."}`), `"role":`, `"`+field+`":"I look first","role":`, 1)
			replies := []string{call, finalResp("done")}
			if stream {
				for i, r := range replies {
					replies[i] = "data: " + strings.Replace(r, `"message":`, `"delta":`, 1) + "\n\ndata: [DONE]\n\n"
				}
			}
			srv, bodies := bodyCaptureServer(t, replies)
			a, _ := newAgent(t, srv.URL)
			a.Stream = stream
			history, _, err := a.RunTurn(context.Background(), []client.ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "x"}})
			srv.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(bodies()[1], `"`+field+`":"I look first"`) {
				t.Errorf("%s, stream %v: the model does not get its thinking back: %s", field, stream, bodies()[1])
			}
			if kept, _ := json.Marshal(history); strings.Contains(string(kept), "I look first") {
				t.Errorf("%s, stream %v: the thinking is in the saved history", field, stream)
			}
		}
	}
}

func TestARefusedCallDoesNotGetItsThinkingBack(t *testing.T) {
	call := strings.Replace(toolCallResp("c1", "write_file", `{"path":"a.txt","content":"a"}`), `"role":`, `"reasoning":"I must write","role":`, 1)
	srv, bodies := bodyCaptureServer(t, []string{call, finalResp("done")})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	a.Confirm = func(string, string) (bool, error) { return false, nil }
	if _, err := a.Run(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if b := bodies()[1]; strings.Contains(b, "I must write") || !strings.Contains(b, "declined this call") {
		t.Errorf("second request: %s", b)
	}
}

func TestCompactionLeavesOutOldThinkingFirst(t *testing.T) {
	round := func(id string) []client.ChatMessage {
		c := client.ToolCall{ID: id, Type: "function", Function: client.FunctionCall{Name: "list_dir", Arguments: "{}"}}
		return []client.ChatMessage{
			{Role: "assistant", Reasoning: strings.Repeat("hm ", 2000), ToolCalls: []client.ToolCall{c}},
			{Role: "tool", ToolCallID: id, Content: strings.Repeat("f", 2500)},
		}
	}
	msgs := append([]client.ChatMessage{{Role: "user", Content: "x"}}, append(round("1"), round("2")...)...)
	a := &Agent{ContextWindow: 5000, MaxTokens: 500}
	out, ok := a.compactOnce(context.Background(), msgs, nil)
	if !ok || out[1].Reasoning != "" || out[3].Reasoning == "" || out[4].Content != msgs[4].Content || msgs[1].Reasoning == "" {
		t.Errorf("ok %v, thinking %d and %d bytes, result %d bytes", ok, len(out[1].Reasoning), len(out[3].Reasoning), len(out[4].Content))
	}
}

func TestCutsKeepWholeRunes(t *testing.T) {
	s := strings.Repeat("é", 50)
	for n := 0; n <= len(s); n++ {
		if !utf8.ValidString(cutHead(s, n)) || !utf8.ValidString(cutTail(s, n)) {
			t.Fatalf("broken rune at %d", n)
		}
	}
	if cutHead(s, 10) != strings.Repeat("é", 5) {
		t.Error("a cut that already is on a boundary must keep every byte")
	}
}

func TestContextOverflowReadsWhatServersSay(t *testing.T) {
	for msg, window := range map[string]int{
		"API error (400): This model's maximum context length is 9000 tokens.":                    9000,
		"API error (400): Input length (160155) exceeds model's maximum context length (131072).": 131072,
		"API error (400): the request exceeds the available context size, try increasing it":      0,
		"API error (400): prompt is longer than the maximum context length":                       0,
		"API error (400): max_tokens is too large":                                                -1,
	} {
		a := &Agent{}
		if got := a.contextOverflow(errors.New(msg)); got != (window >= 0) || a.ContextWindow != max(window, 0) {
			t.Errorf("%s: %v, window %d", msg, got, a.ContextWindow)
		}
	}
}
