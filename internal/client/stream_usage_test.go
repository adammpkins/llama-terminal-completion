package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const usageStream = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n" +
	"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1,\"total_tokens\":4}}\n\ndata: [DONE]\n\n"

func usageServer(t *testing.T, handle func(body string, n int, w http.ResponseWriter)) (*Client, *[]string) {
	t.Helper()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		handle(string(b), len(bodies), w)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "m"), &bodies
}

var hi = []ChatMessage{{Role: "user", Content: "Hi"}}

func TestStreamAsksForUsage(t *testing.T) {
	c, bodies := usageServer(t, func(_ string, _ int, w http.ResponseWriter) { _, _ = io.WriteString(w, usageStream) })
	res, err := c.ChatCompletionStreamWithOptions(hi, CompletionOptions{}, nil)
	if err != nil || res.Usage.TotalTokens != 4 {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if !strings.Contains((*bodies)[0], `"stream_options":{"include_usage":true}`) {
		t.Errorf("request = %s", (*bodies)[0])
	}
}

func TestOnlyStreamsCarryStreamOptions(t *testing.T) {
	c, bodies := usageServer(t, func(_ string, _ int, w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"x"}}]}`)
	})
	if _, err := c.ChatCompletionWithOptions(hi, CompletionOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*bodies)[0], "stream_options") {
		t.Error("servers reject stream_options on a request that does not stream")
	}
}

func TestStreamFallsBackWhenTheServerRejectsTheOption(t *testing.T) {
	for _, status := range []int{400, 422} {
		c, bodies := usageServer(t, func(body string, _ int, w http.ResponseWriter) {
			if strings.Contains(body, "stream_options") {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"message":"Extra inputs are not permitted: stream_options"}}`)
				return
			}
			_, _ = io.WriteString(w, usageStream)
		})
		for i := 0; i < 2; i++ {
			if res, err := c.ChatCompletionStreamWithOptions(hi, CompletionOptions{}, nil); err != nil || res.Content != "hi" {
				t.Fatalf("status %d: res %+v, err %v", status, res, err)
			}
		}
		if len(*bodies) != 3 {
			t.Errorf("status %d: %d requests, want 3: the refusal must be remembered", status, len(*bodies))
		}
	}
}

func TestStreamDoesNotRetryOtherBadRequests(t *testing.T) {
	c, bodies := usageServer(t, func(_ string, _ int, w http.ResponseWriter) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"message":"context length exceeded"}}`)
	})
	_, err := c.ChatCompletionStreamWithOptions(hi, CompletionOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "context length exceeded") || len(*bodies) != 1 {
		t.Errorf("err %v after %d requests", err, len(*bodies))
	}
}
