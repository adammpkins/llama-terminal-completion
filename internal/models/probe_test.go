package models

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

func TestMain(m *testing.M) {
	client.DisableRetryBackoffForTest()
	os.Exit(m.Run())
}

// mockModel is an httptest server that plays a well-behaved model, with knobs
// for the failure modes under test.
type mockModel struct {
	server *httptest.Server

	mu         sync.Mutex
	chatReqs   int
	toolReqs   int
	modelsReqs int

	wrongCityOn  map[string]bool // cities whose ask gets the wrong city called back
	failCity     map[string]bool // cities whose ask gets a 500
	visionStatus int             // 0: answer with visionAnswer; else HTTP status
	visionAnswer string
	noUsage      bool
}

func newMockModel(t *testing.T) *mockModel {
	t.Helper()
	m := &mockModel{visionAnswer: "red"}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			m.handleChat(w, r)
		case "/models":
			m.mu.Lock()
			m.modelsReqs++
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data":   []map[string]any{{"id": "test-model", "object": "model", "max_model_len": 8192}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockModel) counts() (chat, tools, models int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chatReqs, m.toolReqs, m.modelsReqs
}

func (m *mockModel) handleChat(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.chatReqs++
	m.mu.Unlock()

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad body")
		return
	}
	var pr mockChatReq
	if err := json.Unmarshal(body, &pr); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad json")
		return
	}
	text := lastUserText(pr)
	switch {
	case text == "Say OK.":
		writeCompletion(w, "OK", nil, client.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5})
	case strings.HasPrefix(text, "Write about 150 words"):
		usage := client.Usage{PromptTokens: 12, CompletionTokens: 150, TotalTokens: 162}
		if m.noUsage {
			usage = client.Usage{}
		}
		writeCompletion(w, "The sea stretches beyond the horizon, grey and restless.", nil, usage)
	case strings.HasPrefix(text, "What is the weather in"):
		m.mu.Lock()
		m.toolReqs++
		m.mu.Unlock()
		city, unit := parseWeatherAsk(text)
		if m.failCity[city] {
			writeAPIError(w, http.StatusInternalServerError, "boom")
			return
		}
		args := map[string]any{"city": city, "unit": unit}
		if m.wrongCityOn[city] {
			args["city"] = "Wrongville"
		}
		b, _ := json.Marshal(args)
		calls := []client.ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: client.FunctionCall{Name: "get_weather", Arguments: string(b)},
		}}
		writeCompletion(w, "", calls, client.Usage{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
	case bytes.Contains(body, []byte("image_url")):
		if m.visionStatus != 0 {
			writeAPIError(w, m.visionStatus, "images are not supported")
			return
		}
		writeCompletion(w, m.visionAnswer, nil, client.Usage{PromptTokens: 25, CompletionTokens: 1, TotalTokens: 26})
	default:
		writeAPIError(w, http.StatusBadRequest, "unexpected prompt")
	}
}

type mockChatReq struct {
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// lastUserText returns the text of the last user message, whether its content
// is a plain string or an array of parts.
func lastUserText(r mockChatReq) string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role != "user" {
			continue
		}
		var s string
		if err := json.Unmarshal(r.Messages[i].Content, &s); err == nil {
			return s
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(r.Messages[i].Content, &parts); err == nil {
			var b strings.Builder
			for _, p := range parts {
				if p.Type == "text" {
					b.WriteString(p.Text)
				}
			}
			return b.String()
		}
	}
	return ""
}

var weatherAskRe = regexp.MustCompile(`(?i)weather in (\w+)\? use (\w+)\.`)

func parseWeatherAsk(text string) (city, unit string) {
	mm := weatherAskRe.FindStringSubmatch(text)
	if len(mm) != 3 {
		return "", ""
	}
	return mm[1], strings.ToLower(mm[2])
}

func writeCompletion(w http.ResponseWriter, content string, calls []client.ToolCall, usage client.Usage) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(client.ChatCompletionResponse{
		ID:      "cmpl-test",
		Object:  "chat.completion",
		Created: 1,
		Model:   "test-model",
		Choices: []client.Choice{{
			Index:        0,
			Message:      client.ChatMessage{Role: "assistant", Content: content, ToolCalls: calls},
			FinishReason: "stop",
		}},
		Usage: usage,
	})
}

func writeAPIError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg}})
}

func probeTarget(url string) Target {
	return Target{Name: "test", Model: "test-model", BaseURL: url, APIKey: "key", MaxParallel: 1}
}

// fixedNow pins nowFunc for the test and returns the pinned time.
func fixedNow(t *testing.T) time.Time {
	t.Helper()
	fixed := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	old := nowFunc
	nowFunc = func() time.Time { return fixed }
	t.Cleanup(func() { nowFunc = old })
	return fixed
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestProbePerfectModel(t *testing.T) {
	m := newMockModel(t)
	fixed := fixedNow(t)
	var steps []string
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{
		Progress: func(step string) { steps = append(steps, step) },
	})

	if p.Model != "test-model" || p.BaseURL != m.server.URL {
		t.Fatalf("identity = %q %q, want %q %q", p.Model, p.BaseURL, "test-model", m.server.URL)
	}
	if !p.ProbedAt.Equal(fixed) {
		t.Errorf("ProbedAt = %v, want %v", p.ProbedAt, fixed)
	}
	if p.TokensPerSecond < 30 {
		t.Errorf("TokensPerSecond = %v, want at least 30 (150 tokens in under 5 s)", p.TokensPerSecond)
	}
	if p.ToolTries != 5 || p.ToolOK != 5 {
		t.Errorf("ToolTries/ToolOK = %d/%d, want 5/5", p.ToolTries, p.ToolOK)
	}
	if p.MedianCallMs < 0 || p.MedianCallMs > 5000 {
		t.Errorf("MedianCallMs = %d, out of range", p.MedianCallMs)
	}
	if p.Vision == nil || !*p.Vision {
		t.Errorf("Vision = %v, want true", p.Vision)
	}
	if p.ContextWindow != 8192 {
		t.Errorf("ContextWindow = %d, want 8192 from discovery", p.ContextWindow)
	}
	if len(p.Errors) != 0 {
		t.Errorf("Errors = %v, want none", p.Errors)
	}
	want := []string{"speed", "tools", "vision", "context"}
	if !equalStrings(steps, want) {
		t.Errorf("progress steps = %v, want %v", steps, want)
	}
	chat, tools, models := m.counts()
	if chat != 8 || tools != 5 || models != 1 {
		t.Errorf("requests: chat=%d tools=%d models=%d, want 8/5/1", chat, tools, models)
	}
}

func TestProbeWrongCityTwice(t *testing.T) {
	m := newMockModel(t)
	m.wrongCityOn = map[string]bool{"Tokyo": true, "Cairo": true}
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{})

	if p.ToolTries != 5 || p.ToolOK != 3 {
		t.Fatalf("ToolTries/ToolOK = %d/%d, want 5/3", p.ToolTries, p.ToolOK)
	}
	if len(p.Errors) != 0 {
		t.Errorf("Errors = %v, want none", p.Errors)
	}
	if _, tools, _ := m.counts(); tools != 5 {
		t.Errorf("tool requests = %d, want 5", tools)
	}
}

func TestProbeToolRequestError(t *testing.T) {
	m := newMockModel(t)
	m.failCity = map[string]bool{"Paris": true}
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{})

	if p.ToolTries != 4 || p.ToolOK != 4 {
		t.Fatalf("ToolTries/ToolOK = %d/%d, want 4/4", p.ToolTries, p.ToolOK)
	}
	if len(p.Errors) != 1 || !strings.Contains(p.Errors[0], "tool try 3") {
		t.Fatalf("Errors = %v, want one line naming tool try 3", p.Errors)
	}
}

func TestProbeToolTriesOption(t *testing.T) {
	m := newMockModel(t)
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{ToolTries: 2})

	if p.ToolTries != 2 || p.ToolOK != 2 {
		t.Fatalf("ToolTries/ToolOK = %d/%d, want 2/2", p.ToolTries, p.ToolOK)
	}
	if _, tools, _ := m.counts(); tools != 2 {
		t.Errorf("tool requests = %d, want 2", tools)
	}
}

func TestProbeVisionRefused(t *testing.T) {
	m := newMockModel(t)
	m.visionStatus = http.StatusBadRequest
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{})

	if p.Vision == nil || *p.Vision {
		t.Fatalf("Vision = %v, want false", p.Vision)
	}
	if len(p.Errors) != 0 {
		t.Errorf("Errors = %v, want none", p.Errors)
	}
}

func TestProbeVisionServerError(t *testing.T) {
	m := newMockModel(t)
	m.visionStatus = http.StatusInternalServerError
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{})

	if p.Vision != nil {
		t.Fatalf("Vision = %v, want nil", *p.Vision)
	}
	if len(p.Errors) != 1 || !strings.Contains(p.Errors[0], "vision") || !strings.Contains(p.Errors[0], "API error (500)") {
		t.Fatalf("Errors = %v, want one vision line with the 500 status", p.Errors)
	}
}

func TestProbeNoUsage(t *testing.T) {
	m := newMockModel(t)
	m.noUsage = true
	p := Probe(context.Background(), probeTarget(m.server.URL), ProbeOptions{})

	if p.TokensPerSecond != 0 {
		t.Errorf("TokensPerSecond = %v, want 0", p.TokensPerSecond)
	}
	if len(p.Errors) != 1 || !strings.Contains(p.Errors[0], "speed") || !strings.Contains(p.Errors[0], "no token usage") {
		t.Fatalf("Errors = %v, want one speed line about missing usage", p.Errors)
	}
}

func TestProbeCancelledContext(t *testing.T) {
	m := newMockModel(t)
	fixed := fixedNow(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := Probe(ctx, probeTarget(m.server.URL), ProbeOptions{})

	if !p.ProbedAt.Equal(fixed) {
		t.Errorf("ProbedAt = %v, want %v", p.ProbedAt, fixed)
	}
	if len(p.Errors) != 1 || !strings.Contains(p.Errors[0], "context canceled") {
		t.Fatalf("Errors = %v, want exactly one cancellation line", p.Errors)
	}
	if p.ToolTries != 0 || p.Vision != nil || p.TokensPerSecond != 0 || p.ContextWindow != 0 {
		t.Errorf("partial results after cancel: %+v", p)
	}
	chat, _, models := m.counts()
	if chat != 0 || models != 0 {
		t.Errorf("requests after cancel: chat=%d models=%d, want 0/0", chat, models)
	}
}

func TestProbeContextWindowFromTarget(t *testing.T) {
	m := newMockModel(t)
	tg := probeTarget(m.server.URL)
	tg.ContextWindow = 4096
	p := Probe(context.Background(), tg, ProbeOptions{})

	if p.ContextWindow != 4096 {
		t.Fatalf("ContextWindow = %d, want 4096 from the target", p.ContextWindow)
	}
	if _, _, models := m.counts(); models != 0 {
		t.Errorf("discovery requests = %d, want 0", models)
	}
}
