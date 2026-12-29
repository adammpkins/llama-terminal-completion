package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerThatRefusesThinkingIsAskedWithoutIt(t *testing.T) {
	for _, stream := range []bool{false, true} {
		var withThinking, requests int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			requests++
			if strings.Contains(string(body), "I look first") {
				withThinking++
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"property 'reasoning' is unsupported"}}`)
				return
			}
			if stream {
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				return
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		}))
		c := NewClient(srv.URL, "", "m")
		messages := []ChatMessage{{Role: "assistant", Reasoning: "I look first"}, {Role: "user", Content: "x"}}
		for range 2 {
			var err error
			if stream {
				_, err = c.ChatCompletionStreamWithOptions(messages, CompletionOptions{}, nil)
			} else {
				_, err = c.ChatCompletionWithOptions(messages, CompletionOptions{})
			}
			if err != nil {
				t.Fatalf("stream %v: %v", stream, err)
			}
		}
		srv.Close()
		if withThinking != 1 || requests != 3 {
			t.Errorf("stream %v: %d of %d requests carried the thinking, want 1 of 3", stream, withThinking, requests)
		}
		if messages[0].Reasoning == "" {
			t.Errorf("stream %v: the caller's messages were changed", stream)
		}
	}
}
