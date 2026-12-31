package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

// A model that thinks until its limit gets a second try without thinking, or
// with more room when the server refuses to switch thinking off.
func TestConjureAsksAgainWhenAModelOnlyThinks(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		t.Run(fmt.Sprint("server refuses reasoning_effort: ", refuses), func(t *testing.T) {
			isolated := t.TempDir()
			oldDir := conversationsConfigDirFunc
			conversationsConfigDirFunc = func() (string, error) { return isolated, nil }
			defer func() { conversationsConfigDirFunc = oldDir }()
			if err := os.MkdirAll(filepath.Join(isolated, "lt"), 0o700); err != nil {
				t.Fatal(err)
			}
			var limits []int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					MaxTokens       int    `json:"max_tokens"`
					ReasoningEffort string `json:"reasoning_effort"`
					Stream          bool   `json:"stream"`
				}
				_ = json.NewDecoder(r.Body).Decode(&q)
				limits = append(limits, q.MaxTokens)
				if !q.Stream {
					t.Error("the request is not streamed")
				}
				if q.ReasoningEffort != "" && refuses {
					http.Error(w, `{"error":{"message":"unknown field reasoning_effort"}}`, http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if q.ReasoningEffort == "none" || q.MaxTokens > 8000 {
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					return
				}
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"hm\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()
			old := cfg
			defer func() { cfg, conjureNoThinking = old, "" }()
			cfg = &config.Config{BaseURL: srv.URL, Model: "m"}
			got, err := askConjureModel(context.Background(), []client.ChatMessage{{Role: "user", Content: "x"}})
			if err != nil || got != "done" {
				t.Fatalf("got %q %v after limits %v", got, err, limits)
			}
			if want := map[bool]int{false: 2, true: 3}[refuses]; len(limits) != want {
				t.Errorf("limits %v, want %d requests", limits, want)
			}
			// It remembers what worked, also in the next run.
			limits, conjureNoThinking = nil, ""
			got, err = askConjureModel(context.Background(), []client.ChatMessage{{Role: "user", Content: "y"}})
			if want := map[bool]int{false: 1, true: 3}[refuses]; err != nil || got != "done" || len(limits) != want {
				t.Errorf("the next question: %q %v after limits %v, want %d requests", got, err, limits, want)
			}
		})
	}
}
