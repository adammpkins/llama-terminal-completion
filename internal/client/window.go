package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// discoverTimeout bounds the whole discovery pass so a slow or hung server
// cannot stall the caller.
const discoverTimeout = 2 * time.Second

// maxProbeBody caps how much of any probe response body is read.
const maxProbeBody = 4 << 20 // 4 MiB

// DiscoverContextWindow asks the running server how many tokens it accepts
// for c.Model and returns that number, or 0 when no probed endpoint says.
// It never falls back to a trained size such as n_ctx_train: the serving
// window is often much smaller, and a wrong number would make the agent
// skip compaction.
func (c *Client) DiscoverContextWindow(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()

	base := strings.TrimRight(c.BaseURL, "/")
	root := strings.TrimSuffix(base, "/v1")

	probes := []struct {
		url     string
		extract func([]byte) int
	}{
		{base + "/models", extractVLLM(c.Model)},
		{root + "/props", extractProps},
		{root + "/api/v0/models", extractLMStudio(c.Model)},
		{root + "/api/ps", extractOllama(c.Model)},
	}

	// Copy the client's HTTP client but never follow a redirect: the API key
	// must stay on the configured host.
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{}
	}
	probeClient := *httpc
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	// All probes run at once, each into its own slot; the first positive
	// answer in probe order wins.
	results := make([]int, len(probes))
	var wg sync.WaitGroup
	for i, p := range probes {
		wg.Add(1)
		go func(i int, url string, extract func([]byte) int) {
			defer wg.Done()
			results[i] = probeForSize(ctx, c, &probeClient, url, extract)
		}(i, p.url, p.extract)
	}
	wg.Wait()

	for _, n := range results {
		if n > 0 {
			return n
		}
	}
	return 0
}

// probeForSize GETs url exactly once and extracts a context-window size from
// the body. Any error, non-200 status, non-JSON body or non-positive size
// yields 0, meaning "the server does not say".
func probeForSize(ctx context.Context, c *Client, httpc *http.Client, url string, extract func([]byte) int) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	c.setHeaders(req)

	resp, err := httpc.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody))
	if err != nil {
		return 0
	}
	return extract(body)
}

// extractVLLM reads max_model_len of the entry whose id matches model from a
// vLLM /models response.
func extractVLLM(model string) func([]byte) int {
	return func(body []byte) int {
		var payload struct {
			Data []struct {
				ID          string `json:"id"`
				MaxModelLen int    `json:"max_model_len"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return 0
		}
		for _, m := range payload.Data {
			if m.ID == model {
				return m.MaxModelLen
			}
		}
		return 0
	}
}

// extractProps reads default_generation_settings.n_ctx from a llama.cpp
// /props response.
func extractProps(body []byte) int {
	var payload struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return 0
	}
	return payload.DefaultGenerationSettings.NCtx
}

// extractLMStudio reads loaded_context_length of the entry whose id matches
// model from an LM Studio /api/v0/models response. max_context_length is the
// trained size and is deliberately ignored.
func extractLMStudio(model string) func([]byte) int {
	return func(body []byte) int {
		var payload struct {
			Data []struct {
				ID                  string `json:"id"`
				LoadedContextLength int    `json:"loaded_context_length"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return 0
		}
		for _, m := range payload.Data {
			if m.ID == model {
				return m.LoadedContextLength
			}
		}
		return 0
	}
}

// extractOllama reads context_length of the loaded model from an Ollama
// /api/ps response; only loaded models are listed there. "m" and "m:latest"
// name the same model.
func extractOllama(model string) func([]byte) int {
	want := normalizeOllamaName(model)
	return func(body []byte) int {
		var payload struct {
			Models []struct {
				Name          string `json:"name"`
				Model         string `json:"model"`
				ContextLength int    `json:"context_length"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return 0
		}
		for _, m := range payload.Models {
			if normalizeOllamaName(m.Name) == want || normalizeOllamaName(m.Model) == want {
				return m.ContextLength
			}
		}
		return 0
	}
}

// normalizeOllamaName folds "m:latest" onto "m" so both spellings match.
func normalizeOllamaName(name string) string {
	return strings.TrimSuffix(name, ":latest")
}
