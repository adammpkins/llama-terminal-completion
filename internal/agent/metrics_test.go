package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// helper to create a client that returns the given usage on each call.
func newMockClient(t *testing.T, usage client.Usage) *client.Client {
	// Prepare a response JSON.
	resp := client.ChatCompletionResponse{
		Choices: []client.Choice{{Message: client.ChatMessage{Role: "assistant", Content: "done"}}},
		Usage:   usage,
	}
	// Encode once.
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal mock response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	// Create client pointing at the test server.
	c := client.NewClient(server.URL, "", "gpt-oss-120b")
	// Use the server's client for transport.
	c.HTTPClient = server.Client()
	return c
}

func TestMetricsAggregationAndReset(t *testing.T) {
	// First run with non‑zero usage.
	mc := newMockClient(t, client.Usage{PromptTokens: 5, CompletionTokens: 10, TotalTokens: 15})
	a := &Agent{Client: mc, Registry: tools.NewRegistry(), MaxIterations: 1, Emit: func(e Event) {}, Audit: func(e AuditEntry) {}}
	if _, err := a.Run(context.Background(), "test"); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if a.Metrics.TotalTokens != 15 {
		t.Fatalf("expected total tokens 15, got %d", a.Metrics.TotalTokens)
	}
	// Second run with zero usage should reset metrics.
	mc2 := newMockClient(t, client.Usage{})
	a.Client = mc2
	if _, err := a.Run(context.Background(), "test2"); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if a.Metrics.TotalTokens != 0 {
		t.Fatalf("expected total tokens 0 after reset, got %d", a.Metrics.TotalTokens)
	}
}

func TestMetricsCostAndDuration(t *testing.T) {
	mc := newMockClient(t, client.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3})
	a := &Agent{Client: mc, Registry: tools.NewRegistry(), MaxIterations: 1, Emit: func(e Event) {}, Audit: func(e AuditEntry) {}}
	start := time.Now()
	if _, err := a.Run(context.Background(), "test"); err != nil {
		t.Fatalf("run error: %v", err)
	}
	elapsed := time.Since(start).Milliseconds()
	if a.Metrics.DurationMs == 0 {
		t.Fatalf("expected non‑zero duration")
	}
	if a.Metrics.Cost != 0.0 {
		t.Fatalf("expected cost 0.0, got %f", a.Metrics.Cost)
	}
	// Both numbers are cut to whole milliseconds, and the run is measured inside
	// the call, so they may differ a little.
	if a.Metrics.DurationMs+50 < elapsed {
		t.Fatalf("recorded duration %d less than actual elapsed %d", a.Metrics.DurationMs, elapsed)
	}
}
