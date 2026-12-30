package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Client is an OpenAI-compatible API client
type Client struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTPClient *http.Client
	// MaxRetries is the number of additional attempts on transient failures
	// (network errors and 429/5xx). Zero means use defaultMaxRetries.
	MaxRetries int

	// streamOptionsDisabled remembers that this server rejected the
	// stream_options field, so later stream requests omit it.
	streamOptionsDisabled atomic.Bool

	// reasoningDisabled remembers that this server refused messages that carry
	// what the model thought.
	reasoningDisabled atomic.Bool
}

// NewClient creates a new API client
func NewClient(baseURL, apiKey, model string) *Client {
	return &Client{
		BaseURL: strings.TrimSuffix(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTPClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
	}
}

const defaultMaxRetries = 2

// retrySleep is the backoff sleep, overridable in tests.
var retrySleep = time.Sleep

// DisableRetryBackoffForTest removes the inter-retry backoff sleep. It is
// intended for use in other packages' tests (e.g. cli) whose mock servers
// return transient statuses; without it those tests would incur real delays.
func DisableRetryBackoffForTest() { retrySleep = func(time.Duration) {} }

func (c *Client) maxRetries() int {
	if c.MaxRetries > 0 {
		return c.MaxRetries
	}
	return defaultMaxRetries
}

// isRetryableStatus reports whether an HTTP status warrants a retry.
func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

// doRequest builds and sends an HTTP request with exponential-backoff retry on
// transient failures (network errors and retryable statuses). The body bytes
// are re-sent on each attempt. On success it returns the response; the caller
// is responsible for closing the body and checking the status.
func (c *Client) doRequest(ctx context.Context, method, urlPath string, body []byte) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	attempts := c.maxRetries() + 1
	var lastErr error
	for attempt := range attempts {
		if attempt > 0 {
			retrySleep(time.Duration(1<<uint(attempt-1)) * 500 * time.Millisecond)
		}

		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+urlPath, reader)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		c.setHeaders(req)

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			continue
		}
		if isRetryableStatus(resp.StatusCode) && attempt < attempts-1 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("transient API error %d", resp.StatusCode)
			continue
		}
		return resp, nil
	}
	return nil, fmt.Errorf("request failed after %d attempts: %w", attempts, lastErr)
}

// CompletionOptions carries the tunable parameters for a chat completion
// request, including the tool-calling and structured-output fields.
type CompletionOptions struct {
	MaxTokens      int
	Temperature    float64
	Tools          []Tool
	ToolChoice     any
	ResponseFormat *ResponseFormat
	Stream         bool
	// ReasoningEffort "none" asks a thinking model to answer at once. Servers
	// that don't know it may refuse the request.
	ReasoningEffort string
	// Context ends the request early when it is cancelled; nil never does.
	Context context.Context
}

// ChatCompletion sends a chat completion request and returns the full response
func (c *Client) ChatCompletion(messages []ChatMessage, maxTokens int, temperature float64) (*ChatCompletionResponse, error) {
	return c.ChatCompletionWithOptions(messages, CompletionOptions{
		MaxTokens:   maxTokens,
		Temperature: temperature,
	})
}

// ChatCompletionWithOptions sends a non-streaming chat completion request with
// the full set of options (tools, tool_choice, response_format). The
// model-quirk handling in buildRequest is applied uniformly.
func (c *Client) ChatCompletionWithOptions(messages []ChatMessage, opts CompletionOptions) (*ChatCompletionResponse, error) {
	opts.Stream = false
	req := c.buildRequest(messages, opts)

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	resp, err := c.doRequest(opts.Context, "POST", "/chat/completions", body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		if c.rejectsReasoning(resp.StatusCode, errBody, req.Messages) {
			return c.ChatCompletionWithOptions(messages, opts)
		}
		return nil, c.handleResponseError(resp, errBody)
	}

	var result ChatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &result, nil
}

// usesMaxCompletionTokens returns true for models that require max_completion_tokens instead of max_tokens
func (c *Client) usesMaxCompletionTokens() bool {
	model := strings.ToLower(c.Model)
	// Models that require max_completion_tokens:
	// - o1 series (o1, o1-mini, o1-preview)
	// - gpt-4o series (but not gpt-4-turbo which uses max_tokens)
	// - gpt-5 and future models
	if strings.HasPrefix(model, "o1") {
		return true
	}
	// gpt-4o and variants use max_completion_tokens
	if strings.Contains(model, "gpt-4o") {
		return true
	}
	// gpt-5 and future models (gpt-5, gpt-6, etc.)
	if strings.HasPrefix(model, "gpt-5") || strings.HasPrefix(model, "gpt-6") ||
		strings.HasPrefix(model, "gpt-7") || strings.HasPrefix(model, "gpt-8") ||
		strings.HasPrefix(model, "gpt-9") {
		return true
	}
	return false
}

// buildRequest creates a ChatCompletionRequest with the correct token parameter for the model
func (c *Client) buildRequest(messages []ChatMessage, opts CompletionOptions) ChatCompletionRequest {
	if c.reasoningDisabled.Load() {
		messages = WithoutReasoning(messages)
	}
	req := ChatCompletionRequest{
		Model:           c.Model,
		Messages:        messages,
		Stream:          opts.Stream,
		Tools:           opts.Tools,
		ToolChoice:      opts.ToolChoice,
		ResponseFormat:  opts.ResponseFormat,
		ReasoningEffort: opts.ReasoningEffort,
	}

	// Determine how to set token limits based on model
	model := strings.ToLower(c.Model)
	isO1 := strings.HasPrefix(model, "o1")
	isGPT4O := strings.Contains(model, "gpt-4o")
	isGPT5Plus := strings.HasPrefix(model, "gpt-5") ||
		strings.HasPrefix(model, "gpt-6") ||
		strings.HasPrefix(model, "gpt-7") ||
		strings.HasPrefix(model, "gpt-8") ||
		strings.HasPrefix(model, "gpt-9")

	// gpt-5+ models: skip token limits entirely (let API use default)
	// o1 and gpt-4o: use max_completion_tokens
	// older models: use max_tokens
	if isGPT5Plus {
		// Don't set any token limit for gpt-5+
	} else if isO1 || isGPT4O {
		req.MaxCompletionTokens = opts.MaxTokens
	} else {
		req.MaxTokens = opts.MaxTokens
	}

	// Only set temperature for models that support it
	// o1 series and gpt-5+ don't support custom temperature
	supportsTemperature := !isO1 && !isGPT5Plus
	if supportsTemperature {
		temperature := opts.Temperature
		req.Temperature = &temperature
	}

	return req
}

// ChatCompletionStream sends a streaming chat completion request
// The callback is called for each content chunk received
func (c *Client) ChatCompletionStream(messages []ChatMessage, maxTokens int, temperature float64, callback func(content string)) error {
	req := c.buildRequest(messages, CompletionOptions{
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Stream:      true,
	})

	body, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	resp, err := c.doRequest(context.Background(), "POST", "/chat/completions", body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return c.handleError(resp)
	}

	return c.processStream(resp.Body, callback)
}

// ChatCompletionStreamWithOptions streams a completion that may include tool
// calls. Content deltas are passed to onContent as they arrive (for live
// display); fragmented tool_calls deltas are reassembled. It returns the fully
// assembled result. onContent may be nil.
//
// The request asks the server to include token usage in the final chunk via
// stream_options.include_usage. A server that rejects the field with 400/422
// gets exactly one retry without it, and the client remembers to omit the
// field from then on; any other error is returned unchanged.
func (c *Client) ChatCompletionStreamWithOptions(messages []ChatMessage, opts CompletionOptions, onContent func(string)) (*StreamResult, error) {
	opts.Stream = true
	req := c.buildRequest(messages, opts)
	if !c.streamOptionsDisabled.Load() {
		req.StreamOptions = &StreamOptions{IncludeUsage: true}
	}

	for attempt := 0; ; attempt++ {
		body, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request: %w", err)
		}

		resp, err := c.doRequest(opts.Context, "POST", "/chat/completions", body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK {
			defer func() { _ = resp.Body.Close() }()
			return c.processStreamFull(resp.Body, onContent)
		}

		errBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		// A 400/422 naming the field means this server predates
		// stream_options: drop it, retry once, and never send it again.
		if attempt == 0 && rejectsStreamOptions(resp.StatusCode, errBody) {
			c.streamOptionsDisabled.Store(true)
			req.StreamOptions = nil
			continue
		}
		if c.rejectsReasoning(resp.StatusCode, errBody, req.Messages) {
			return c.ChatCompletionStreamWithOptions(messages, opts, onContent)
		}
		return nil, c.handleResponseError(resp, errBody)
	}
}

// WithoutReasoning returns a copy of messages without what the model thought.
func WithoutReasoning(messages []ChatMessage) []ChatMessage {
	out := append([]ChatMessage(nil), messages...)
	for i := range out {
		out[i].Reasoning, out[i].ReasoningContent = "", ""
	}
	return out
}

// rejectsReasoning reports whether the server refused the thinking in messages.
// It is then left out of every later request, so this is true at most once for
// a conversation.
func (c *Client) rejectsReasoning(status int, body []byte, messages []ChatMessage) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	sent := slices.ContainsFunc(messages, func(m ChatMessage) bool { return m.Reasoning+m.ReasoningContent != "" })
	if !sent || !strings.Contains(strings.ToLower(string(body)), "reasoning") {
		return false
	}
	c.reasoningDisabled.Store(true)
	return true
}

// rejectsStreamOptions reports whether resp is a 400/422 whose error body
// names the stream_options field, i.e. the server does not accept it.
func rejectsStreamOptions(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	msg := strings.ToLower(string(body))
	return strings.Contains(msg, "stream_options") || strings.Contains(msg, "include_usage")
}

// toolCallAccumulator collects fragmented tool-call deltas by index.
type toolCallAccumulator struct {
	id   string
	typ  string
	name string
	args strings.Builder
}

// processStreamFull parses an SSE stream, streaming content to onContent and
// reassembling tool calls, returning the final StreamResult.
func (c *Client) processStreamFull(body io.Reader, onContent func(string)) (*StreamResult, error) {
	reader := bufio.NewReader(body)
	var content, reasoning, reasoningContent strings.Builder
	finishReason := ""
	var usage Usage
	accs := map[int]*toolCallAccumulator{}
	var order []int

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("error reading stream: %w", err)
		}
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}

		var chunk streamingChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // skip malformed chunks
		}
		// Usage may arrive in a final chunk that carries no choices (Ollama,
		// llama.cpp), so capture it before the empty-choices check below.
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		reasoning.WriteString(choice.Delta.Reasoning)
		reasoningContent.WriteString(choice.Delta.ReasoningContent)
		if choice.Delta.Content != "" {
			content.WriteString(choice.Delta.Content)
			if onContent != nil {
				onContent(choice.Delta.Content)
			}
		}
		for _, tc := range choice.Delta.ToolCalls {
			acc, ok := accs[tc.Index]
			if !ok {
				acc = &toolCallAccumulator{}
				accs[tc.Index] = acc
				order = append(order, tc.Index)
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Type != "" {
				acc.typ = tc.Type
			}
			if tc.Function.Name != "" {
				acc.name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
		if choice.FinishReason != "" {
			finishReason = choice.FinishReason
		}
	}

	result := &StreamResult{
		Content: content.String(), FinishReason: finishReason, Usage: usage,
		Reasoning: reasoning.String(), ReasoningContent: reasoningContent.String(),
	}
	for _, idx := range order {
		acc := accs[idx]
		typ := acc.typ
		if typ == "" {
			typ = "function"
		}
		result.ToolCalls = append(result.ToolCalls, ToolCall{
			ID:       acc.id,
			Type:     typ,
			Function: FunctionCall{Name: acc.name, Arguments: acc.args.String()},
		})
	}
	return result, nil
}

// ListModels fetches available models from the /models endpoint
func (c *Client) ListModels() (*ModelsResponse, error) {
	resp, err := c.doRequest(context.Background(), "GET", "/models", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result ModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &result, nil
}

// Embeddings requests embedding vectors for the given inputs. If model is
// empty, the client's Model is used. The returned slice is index-aligned to
// input.
func (c *Client) Embeddings(input []string, model string) ([][]float32, error) {
	if model == "" {
		model = c.Model
	}
	reqBody := EmbeddingRequest{Model: model, Input: input}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	resp, err := c.doRequest(context.Background(), "POST", "/embeddings", body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result EmbeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	// Order by Index to be safe, then return the raw vectors.
	out := make([][]float32, len(result.Data))
	for _, d := range result.Data {
		if d.Index >= 0 && d.Index < len(out) {
			out[d.Index] = d.Embedding
		}
	}
	return out, nil
}

// setHeaders sets the required HTTP headers for API requests
func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
}

// handleError reads an error response and returns a formatted error
func (c *Client) handleError(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return c.handleResponseError(resp, body)
}

// handleResponseError formats an error from a response whose body has already
// been read; the caller still owns closing resp.Body.
func (c *Client) handleResponseError(resp *http.Response, body []byte) error {
	var errResp ErrorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && errResp.Error.Message != "" {
		return fmt.Errorf("API error (%d): %s%s", resp.StatusCode, errResp.Error.Message, c.missingModelHint(resp, errResp.Error.Message))
	}

	return fmt.Errorf("API error (%d): %s", resp.StatusCode, string(body))
}

// missingModelHint says how to go on when the server does not have the model:
// which ones it has, and how to choose one. It is empty for any other error.
func (c *Client) missingModelHint(resp *http.Response, message string) string {
	msg := strings.ToLower(message)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(msg, "model") ||
		!strings.Contains(msg, "not found") && !strings.Contains(msg, "not exist") ||
		resp.Request != nil && !strings.HasSuffix(resp.Request.URL.Path, "/chat/completions") {
		return ""
	}
	const shown = 6
	var names []string
	if list, err := c.ListModels(); err == nil {
		for _, m := range list.Data {
			names = append(names, m.ID)
		}
	}
	if len(names) == 0 {
		return ". Choose another with -m <name>, or run `lt setup`"
	}
	more := ""
	if len(names) > shown {
		more = fmt.Sprintf(" and %d more", len(names)-shown)
		names = names[:shown]
	}
	return ". This server has " + strings.Join(names, ", ") + more + ". Choose one with -m <name>, or run `lt setup`"
}

// processStream reads and processes Server-Sent Events (SSE) stream
func (c *Client) processStream(body io.Reader, callback func(content string)) error {
	reader := bufio.NewReader(body)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("error reading stream: %w", err)
		}

		line = strings.TrimSpace(line)

		// Skip empty lines
		if line == "" {
			continue
		}

		// Check for SSE data prefix
		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")

		// Check for stream end
		if data == "[DONE]" {
			return nil
		}

		var chunk StreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// Skip malformed chunks
			continue
		}

		// Extract and send content
		if len(chunk.Choices) > 0 {
			content := chunk.Choices[0].Delta.Content
			if content != "" {
				callback(content)
			}
		}
	}
}
