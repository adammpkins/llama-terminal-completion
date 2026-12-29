package models

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// nowFunc supplies the probe timestamp; tests replace it.
var nowFunc = time.Now

// ProbeOptions tunes a Probe run.
type ProbeOptions struct {
	// ToolTries is how many tool-call attempts to make; 0 means 5.
	ToolTries int
	// Progress, if non-nil, is called with a short step name as the probe
	// moves through its stages.
	Progress func(step string)
}

// Probe measures one model. It never fails as a whole: what could not be
// measured goes to Profile.Errors. A cancelled context stops the probe after
// one error line and no further request.
func Probe(ctx context.Context, t Target, opts ProbeOptions) Profile {
	p := Profile{Model: t.Model, BaseURL: t.BaseURL, ProbedAt: nowFunc()}
	tries := opts.ToolTries
	if tries <= 0 {
		tries = 5
	}
	c := client.NewClient(t.BaseURL, t.APIKey, t.Model)
	progress := func(step string) {
		if opts.Progress != nil {
			opts.Progress(step)
		}
	}

	stopped := false
	stop := func() bool {
		if stopped {
			return true
		}
		if err := ctx.Err(); err != nil {
			p.Errors = append(p.Errors, "probe stopped: "+err.Error())
			stopped = true
			return true
		}
		return false
	}

	if !stop() {
		progress("speed")
		probeSpeed(c, &p, stop)
	}
	if !stop() {
		progress("tools")
		probeTools(c, &p, tries, stop)
	}
	if !stop() {
		progress("vision")
		probeVision(c, &p)
	}
	if t.ContextWindow > 0 {
		p.ContextWindow = t.ContextWindow
	} else if !stop() {
		progress("context")
		p.ContextWindow = c.DiscoverContextWindow(ctx)
	}
	return p
}

// probeSpeed warms the model with a throw-away request, then measures tokens
// per second on one timed completion.
func probeSpeed(c *client.Client, p *Profile, stop func() bool) {
	warmup := []client.ChatMessage{{Role: "user", Content: "Say OK."}}
	if _, err := c.ChatCompletionWithOptions(warmup, client.CompletionOptions{MaxTokens: 16}); err != nil {
		p.Errors = append(p.Errors, "warmup: "+err.Error())
	}
	if stop() {
		return
	}

	measure := []client.ChatMessage{{Role: "user", Content: "Write about 150 words about the sea."}}
	start := time.Now()
	resp, err := c.ChatCompletionWithOptions(measure, client.CompletionOptions{MaxTokens: 300, Temperature: 0})
	elapsed := time.Since(start)
	if err != nil {
		p.Errors = append(p.Errors, "speed: "+err.Error())
		return
	}
	if resp.Usage.CompletionTokens == 0 {
		p.Errors = append(p.Errors, "speed: server reported no token usage")
		return
	}
	p.TokensPerSecond = float64(resp.Usage.CompletionTokens) / elapsed.Seconds()
}

// toolAsks are the cities and units the tool stage asks about, one per try.
var toolAsks = []struct {
	city string
	unit string
}{
	{"Oslo", "celsius"},
	{"Tokyo", "fahrenheit"},
	{"Paris", "celsius"},
	{"Cairo", "fahrenheit"},
	{"Lima", "celsius"},
}

// probeTools makes tries requests that each offer the get_weather tool and
// count the ones answered with exactly the asked city and unit.
func probeTools(c *client.Client, p *Profile, tries int, stop func() bool) {
	tool := weatherTool()
	var durations []time.Duration
	for i := range tries {
		if stop() {
			return
		}
		ask := toolAsks[i%len(toolAsks)]
		msgs := []client.ChatMessage{{
			Role:    "user",
			Content: fmt.Sprintf("What is the weather in %s? Use %s.", ask.city, ask.unit),
		}}
		start := time.Now()
		resp, err := c.ChatCompletionWithOptions(msgs, client.CompletionOptions{MaxTokens: 1024, Tools: []client.Tool{tool}})
		dur := time.Since(start)
		if err != nil {
			p.Errors = append(p.Errors, fmt.Sprintf("tool try %d: %v", i+1, err))
			continue
		}
		p.ToolTries++
		durations = append(durations, dur)
		if toolCallOK(resp, ask.city, ask.unit) {
			p.ToolOK++
		}
	}
	p.MedianCallMs = medianMs(durations)
}

// weatherTool is the single tool offered during the tool stage: one required
// city string and one required unit enum.
func weatherTool() client.Tool {
	return client.Tool{
		Type: "function",
		Function: client.FunctionDef{
			Name:        "get_weather",
			Description: "Get the current weather for a city.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string","description":"City name"},"unit":{"type":"string","description":"Temperature unit","enum":["celsius","fahrenheit"]}},"required":["city","unit"],"additionalProperties":false}`),
		},
	}
}

// toolCallOK reports whether the response carries exactly one get_weather
// call whose arguments hold exactly the asked city (case-insensitive) and
// unit and nothing else.
func toolCallOK(resp *client.ChatCompletionResponse, city, unit string) bool {
	if len(resp.Choices) != 1 {
		return false
	}
	calls := resp.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "get_weather" {
		return false
	}
	return validToolArgs(calls[0].Function.Arguments, city, unit)
}

// validToolArgs reports whether args is a JSON object with exactly the keys
// city and unit, matching the asked values.
func validToolArgs(args, city, unit string) bool {
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return false
	}
	if len(m) != 2 {
		return false
	}
	c, ok := m["city"].(string)
	if !ok || !strings.EqualFold(c, city) {
		return false
	}
	u, ok := m["unit"].(string)
	return ok && strings.EqualFold(u, unit)
}

// medianMs returns the median of d in milliseconds, 0 for an empty slice.
func medianMs(d []time.Duration) int64 {
	if len(d) == 0 {
		return 0
	}
	sorted := slices.Clone(d)
	slices.Sort(sorted)
	n := len(sorted)
	var mid float64
	if n%2 == 1 {
		mid = float64(sorted[n/2])
	} else {
		mid = float64(sorted[n/2-1]+sorted[n/2]) / 2
	}
	return int64(mid / float64(time.Millisecond))
}

// probeVision sends a solid red 64x64 PNG as a data URI and checks whether
// the answer names red. A refusal of the request itself counts as "no vision";
// any other failure, such as a wrong key or a rate limit, leaves Vision nil and records an error line.
func probeVision(c *client.Client, p *Profile) {
	uri, err := redImageDataURI()
	if err != nil {
		p.Errors = append(p.Errors, "vision: "+err.Error())
		return
	}
	msgs := []client.ChatMessage{{
		Role: "user",
		Parts: []client.ContentPart{
			{Type: "text", Text: "What colour is this image? Answer with one word."},
			{Type: "image_url", ImageURL: &client.ImageURL{URL: uri}},
		},
	}}
	resp, err := c.ChatCompletionWithOptions(msgs, client.CompletionOptions{MaxTokens: 1024})
	switch {
	case err != nil && refusedImage(err):
		setVision(p, false)
	case err != nil:
		p.Errors = append(p.Errors, "vision: "+err.Error())
	case len(resp.Choices) == 0:
		p.Errors = append(p.Errors, "vision: response had no choices")
	default:
		setVision(p, strings.Contains(strings.ToLower(resp.Choices[0].Message.Content), "red"))
	}
}

func setVision(p *Profile, v bool) {
	p.Vision = &v
}

// apiStatusRe matches the client's "API error (<status>): ..." format.
var apiStatusRe = regexp.MustCompile(`API error \((\d+)\)`)

// refusedImage reports whether the server answered that it cannot take the
// request, as opposed to refusing the caller.
func refusedImage(err error) bool {
	mm := apiStatusRe.FindStringSubmatch(err.Error())
	if len(mm) != 2 {
		return false
	}
	code, _ := strconv.Atoi(mm[1])
	return code == 400 || code == 415 || code == 422
}

// redImageDataURI renders a solid red 64x64 PNG in code and returns it as a
// data URI.
func redImageDataURI() (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", fmt.Errorf("encode test image: %w", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
