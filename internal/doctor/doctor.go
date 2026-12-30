// Package doctor checks that LlamaTerm's configuration and its model server
// are usable, reporting one result per check in a fixed order.
package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"gopkg.in/yaml.v3"
)

// Status is the outcome of one check.
type Status string

// Status values a check can report.
const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
	StatusSkip Status = "skip"
)

// Result is the outcome of one check. Fix names what to change; it is set
// only for warn and fail results.
type Result struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// Input carries everything the checks need. ContextWindow of 0 asks the
// server. ConfigPath and StateDir are the file locations the caller uses.
type Input struct {
	BaseURL       string
	APIKey        string
	Model         string
	ContextWindow int
	ConfigPath    string
	StateDir      string
}

// checkOrder is the fixed order of checks; it also lists the names used to
// emit skip results for checks not yet run.
var checkOrder = []string{
	"config",
	"state folder",
	"endpoint",
	"model",
	"chat",
	"tool calls",
	"context",
	"git",
}

// endpointTimeout bounds the /models request.
const endpointTimeout = 5 * time.Second

// chatTimeout bounds one chat or tool-call request. The first one may have to
// wait for a large model to load.
const chatTimeout = 3 * time.Minute

// answerTokens leaves a model that thinks first enough room to also answer.
const answerTokens = 2048

// minContextWindow is the smallest window the agent works comfortably with.
const minContextWindow = 8192

// toolFix is the fix shown when the model cannot make a valid tool call.
const toolFix = "pick a model with tool support; `lt agent` cannot act without it"

// v1Fix is the fix shown when the server knows none of the paths asked for.
const v1Fix = "many servers need /v1 at the end of base_url"

// probeTool is the single tool offered by the tool-call check.
var probeTool = client.Tool{
	Type: "function",
	Function: client.FunctionDef{
		Name:        "get_current_time",
		Description: "Return the current time.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
	},
}

// nowFunc is the clock, overridable in tests.
var nowFunc = time.Now

// lookPath resolves an executable on PATH, overridable in tests.
var lookPath = exec.LookPath

// doctor runs one pass of the checks.
type doctor struct {
	ctx      context.Context
	in       Input
	onResult func(Result)
	results  []Result
}

// Run executes every check in order and returns their results. onResult, when
// non-nil, receives each result as soon as it is ready. A cancelled ctx ends
// the run: the check in flight and all remaining checks come back as skip.
func Run(ctx context.Context, in Input, onResult func(Result)) []Result {
	d := &doctor{ctx: ctx, in: in, onResult: onResult}

	if !d.stopped() {
		d.emit(checkConfig(d.in))
	}
	if !d.stopped() {
		d.emit(checkStateDir(d.in))
	}

	// Without a readable config nobody knows which server and model are meant.
	if d.results[0].Status == StatusFail && d.ctx.Err() == nil {
		for _, name := range checkOrder[2 : len(checkOrder)-1] {
			d.emit(Result{Name: name, Status: StatusSkip, Detail: "skipped: config check failed"})
		}
		d.emit(checkGit())
		return d.results
	}

	var list []string
	endpointStatus, chatStatus := StatusOK, StatusOK
	if !d.stopped() {
		r, l, st, stopped := d.checkEndpoint()
		if stopped {
			d.abortCurrent("endpoint")
			return d.results
		}
		list, endpointStatus = l, st
		d.emit(r)
	}

	if !d.stopped() {
		d.emit(checkModel(d.in, list, endpointStatus))
	}
	if !d.stopped() {
		r, stopped := d.checkChat(endpointStatus)
		if stopped {
			d.abortCurrent("chat")
			return d.results
		}
		chatStatus = r.Status
		d.emit(r)
	}
	if !d.stopped() {
		r, stopped := d.checkTools(endpointStatus, chatStatus)
		if stopped {
			d.abortCurrent("tool calls")
			return d.results
		}
		d.emit(r)
	}
	if !d.stopped() {
		r, stopped := d.checkContext(endpointStatus)
		if stopped {
			d.abortCurrent("context")
			return d.results
		}
		d.emit(r)
	}
	if !d.stopped() {
		d.emit(checkGit())
	}
	return d.results
}

// stopped reports whether the run must end now; it emits skip results for
// every check not yet run.
func (d *doctor) stopped() bool {
	if d.ctx.Err() != nil {
		d.skipRest("run cancelled")
		return true
	}
	return false
}

// abortCurrent records the in-flight check as skipped and skips the rest.
func (d *doctor) abortCurrent(name string) {
	d.emit(Result{Name: name, Status: StatusSkip, Detail: "skipped: run cancelled"})
	d.skipRest("run cancelled")
}

// skipRest emits a skip result for every check after the ones already run.
func (d *doctor) skipRest(reason string) {
	for _, name := range checkOrder[len(d.results):] {
		d.emit(Result{Name: name, Status: StatusSkip, Detail: "skipped: " + reason})
	}
}

// emit redacts the API key from the result, records it, and hands it to
// onResult.
func (d *doctor) emit(r Result) {
	r.Detail = redact(r.Detail, d.in.APIKey)
	r.Fix = redact(r.Fix, d.in.APIKey)
	d.results = append(d.results, r)
	if d.onResult != nil {
		d.onResult(r)
	}
}

// checkConfig validates the config file: missing is ok (defaults apply),
// unreadable or invalid YAML is fail. The file must hold a YAML mapping.
func checkConfig(in Input) Result {
	name := "config"
	if in.ConfigPath == "" {
		return Result{Name: name, Status: StatusOK, Detail: "using defaults"}
	}
	data, err := os.ReadFile(in.ConfigPath)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{Name: name, Status: StatusOK, Detail: "no config file at " + in.ConfigPath + "; using defaults"}
		}
		return Result{Name: name, Status: StatusFail, Detail: "cannot read " + in.ConfigPath + ": " + err.Error()}
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "invalid YAML in " + in.ConfigPath + ": " + err.Error()}
	}
	r := Result{Name: name, Status: StatusOK, Detail: "config file is valid at " + in.ConfigPath}
	unknown, replacedBy, err := config.CheckFile(in.ConfigPath)
	if err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "wrong value in " + in.ConfigPath + ": " + err.Error()}
	}
	if len(replacedBy) > 0 {
		r.Detail += "; replaced by the environment: " + strings.Join(replacedBy, ", ")
	}
	if len(unknown) > 0 {
		r.Status = StatusWarn
		r.Detail = "lt does not know these keys and ignores them: " + strings.Join(unknown, ", ")
		r.Fix = "correct the names in " + in.ConfigPath
	}
	return r
}

// checkStateDir verifies a temporary file can be created, written and
// deleted in StateDir, creating the folder when needed.
func checkStateDir(in Input) Result {
	name := "state folder"
	if in.StateDir == "" {
		return Result{Name: name, Status: StatusFail, Detail: "no state directory configured"}
	}
	if err := os.MkdirAll(in.StateDir, 0o700); err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "cannot create " + in.StateDir + ": " + err.Error()}
	}
	f, err := os.CreateTemp(in.StateDir, "doctor-*")
	if err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "cannot create a file in " + in.StateDir + ": " + err.Error()}
	}
	path := f.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := f.Write([]byte("doctor")); err != nil {
		_ = f.Close()
		return Result{Name: name, Status: StatusFail, Detail: "cannot write to " + in.StateDir + ": " + err.Error()}
	}
	if err := f.Close(); err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "cannot close " + path + ": " + err.Error()}
	}
	if err := os.Remove(path); err != nil {
		return Result{Name: name, Status: StatusFail, Detail: "cannot delete " + path + ": " + err.Error()}
	}
	return Result{Name: name, Status: StatusOK, Detail: "create, write and delete succeeded in " + in.StateDir}
}

// checkEndpoint GETs BaseURL + "/models". Connection errors and 401/403 are
// fail, 404 is warn (a chat request may still work), anything else 2xx is ok
// with the parsed model list. It reports whether the run was cancelled while
// waiting.
func (d *doctor) checkEndpoint() (Result, []string, Status, bool) {
	name := "endpoint"
	if d.in.BaseURL == "" {
		return Result{Name: name, Status: StatusFail, Detail: "base_url is empty"}, nil, StatusFail, false
	}
	urlStr := strings.TrimSuffix(d.in.BaseURL, "/") + "/models"

	resp, err, cancelled := runWithCancel(d.ctx, func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(d.ctx, http.MethodGet, urlStr, nil)
		if err != nil {
			return nil, err
		}
		if d.in.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+d.in.APIKey)
		}
		c := &http.Client{Timeout: endpointTimeout}
		return c.Do(req)
	})
	if cancelled {
		return Result{}, nil, StatusFail, true
	}
	if err != nil {
		if d.ctx.Err() != nil {
			return Result{}, nil, StatusFail, true
		}
		return Result{
			Name:   name,
			Status: StatusFail,
			Detail: "cannot connect to " + urlStr + ": " + err.Error(),
			Fix:    "start the server (ollama serve) or set base_url",
		}, nil, StatusFail, false
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var mr client.ModelsResponse
		if err := json.Unmarshal(body, &mr); err != nil {
			return Result{Name: name, Status: StatusFail, Detail: "unparseable /models response: " + err.Error()}, nil, StatusFail, false
		}
		names := make([]string, 0, len(mr.Data))
		for _, m := range mr.Data {
			names = append(names, m.ID)
		}
		return Result{Name: name, Status: StatusOK, Detail: "server reachable at " + urlStr}, names, StatusOK, false
	case http.StatusUnauthorized, http.StatusForbidden:
		return Result{
			Name:   name,
			Status: StatusFail,
			Detail: fmt.Sprintf("server rejected the credentials (HTTP %d): %s", resp.StatusCode, errorMessage(body)),
			Fix:    "set LT_API_KEY",
		}, nil, StatusFail, false
	case http.StatusNotFound:
		return Result{
			Name:   name,
			Status: StatusWarn,
			Detail: "no /models endpoint (HTTP 404); a chat request may still work",
			Fix:    v1Fix,
		}, nil, StatusWarn, false
	default:
		return Result{
			Name:   name,
			Status: StatusFail,
			Detail: fmt.Sprintf("unexpected HTTP %d from /models: %s", resp.StatusCode, errorMessage(body)),
		}, nil, StatusFail, false
	}
}

// checkModel verifies the configured model is in the server's list, where
// "name" and "name:latest" name the same model. When the endpoint failed or
// has no /models endpoint the check is skipped with the reason.
func checkModel(in Input, list []string, endpointStatus Status) Result {
	name := "model"
	switch endpointStatus {
	case StatusFail:
		return Result{Name: name, Status: StatusSkip, Detail: "skipped: endpoint check failed"}
	case StatusWarn:
		return Result{Name: name, Status: StatusSkip, Detail: "skipped: server has no /models endpoint"}
	}
	if in.Model == "" {
		return Result{Name: name, Status: StatusFail, Detail: "model is empty"}
	}
	for _, id := range list {
		if normalizeModel(id) == normalizeModel(in.Model) {
			return Result{Name: name, Status: StatusOK, Detail: "model " + in.Model + " is available"}
		}
	}
	detail := "model " + in.Model + " is not in the server's list"
	if len(list) > 0 {
		shown := list
		if len(shown) > 5 {
			shown = shown[:5]
		}
		detail += " (available: " + strings.Join(shown, ", ") + ")"
	}
	r := Result{Name: name, Status: StatusFail, Detail: detail}
	r.Fix = modelFix(in)
	return r
}

// modelFix suggests pulling the model, but only for Ollama's default port;
// other servers manage their model lists differently. Without a config file
// the missing model is most likely just the built-in default, so lt setup
// comes first.
func modelFix(in Input) string {
	pull := ""
	if portOf(in.BaseURL) == "11434" {
		pull = "ollama pull " + in.Model
	}
	if in.ConfigPath == "" {
		return pull
	}
	if _, err := os.Stat(in.ConfigPath); !os.IsNotExist(err) {
		return pull
	}
	if pull == "" {
		return "lt setup"
	}
	return "lt setup (or: " + pull + ")"
}

// checkChat sends "Reply with OK.". An empty answer is
// warn, an error is fail; the detail always carries the time taken.
func (d *doctor) checkChat(endpointStatus Status) (Result, bool) {
	name := "chat"
	if endpointStatus == StatusFail {
		return Result{Name: name, Status: StatusSkip, Detail: "skipped: endpoint check failed"}, false
	}
	start := nowFunc()
	resp, err, cancelled := runWithCancel(d.ctx, func() (*client.ChatCompletionResponse, error) {
		c := newChatClient(d.in)
		return c.ChatCompletionWithOptions(
			[]client.ChatMessage{{Role: "user", Content: "Reply with OK."}},
			client.CompletionOptions{MaxTokens: answerTokens},
		)
	})
	if cancelled || (err != nil && d.ctx.Err() != nil) {
		return Result{}, true
	}
	elapsed := nowFunc().Sub(start).Round(10 * time.Millisecond)
	if err != nil {
		r := Result{Name: name, Status: StatusFail, Detail: fmt.Sprintf("chat request failed in %s: %s", elapsed, err.Error())}
		if endpointStatus == StatusWarn {
			r.Fix = v1Fix
		}
		return r, false
	}
	content := ""
	if len(resp.Choices) > 0 {
		content = resp.Choices[0].Message.Content
	}
	if content == "" {
		return Result{Name: name, Status: StatusWarn, Detail: fmt.Sprintf("empty answer in %s", elapsed)}, false
	}
	return Result{Name: name, Status: StatusOK, Detail: fmt.Sprintf("answered in %s", elapsed)}, false
}

// checkTools offers one simple tool and asks for it. Any response without a
// valid call of that tool is fail.
func (d *doctor) checkTools(endpointStatus, chatStatus Status) (Result, bool) {
	name := "tool calls"
	if endpointStatus != StatusFail && chatStatus == StatusFail {
		return Result{Name: name, Status: StatusSkip, Detail: "skipped: chat check failed"}, false
	}
	if endpointStatus == StatusFail {
		return Result{Name: name, Status: StatusSkip, Detail: "skipped: endpoint check failed"}, false
	}
	start := nowFunc()
	resp, err, cancelled := runWithCancel(d.ctx, func() (*client.ChatCompletionResponse, error) {
		c := newChatClient(d.in)
		return c.ChatCompletionWithOptions(
			[]client.ChatMessage{{Role: "user", Content: "What time is it now? Use the get_current_time tool to find out."}},
			client.CompletionOptions{MaxTokens: answerTokens, Tools: []client.Tool{probeTool}},
		)
	})
	if cancelled || (err != nil && d.ctx.Err() != nil) {
		return Result{}, true
	}
	elapsed := nowFunc().Sub(start).Round(10 * time.Millisecond)
	if err != nil {
		return Result{
			Name:   name,
			Status: StatusFail,
			Detail: fmt.Sprintf("tool call request failed in %s: %s", elapsed, err.Error()),
			Fix:    toolFix,
		}, false
	}
	if validToolCall(resp) {
		return Result{Name: name, Status: StatusOK, Detail: "model called " + probeTool.Function.Name}, false
	}
	return Result{Name: name, Status: StatusFail, Detail: "model did not make a valid tool call", Fix: toolFix}, false
}

// checkContext reports the context window: Input.ContextWindow when set,
// otherwise whatever the server says. Unknown is warn; under 8192 is warn,
// with an Ollama-specific fix when the URL has port 11434. When the window
// must be discovered and the endpoint failed, the check is skipped.
func (d *doctor) checkContext(endpointStatus Status) (Result, bool) {
	name := "context"
	window := d.in.ContextWindow
	if window <= 0 {
		if endpointStatus == StatusFail {
			return Result{Name: name, Status: StatusSkip, Detail: "skipped: endpoint check failed"}, false
		}
		window = newChatClient(d.in).DiscoverContextWindow(d.ctx)
		if d.ctx.Err() != nil {
			return Result{}, true
		}
	}
	switch {
	case window <= 0:
		return Result{Name: name, Status: StatusWarn, Detail: "context window unknown (the server did not report one)",
			Fix: "set context_window in the config file to the number of tokens the model takes"}, false
	case window < minContextWindow:
		r := Result{Name: name, Status: StatusWarn, Detail: fmt.Sprintf("context window is %d tokens (under %d)", window, minContextWindow)}
		r.Fix = contextFix(d.in)
		return r, false
	default:
		return Result{Name: name, Status: StatusOK, Detail: fmt.Sprintf("context window is %d tokens", window)}, false
	}
}

// contextFix names the Ollama environment variable that raises the serving
// window; it is only offered when the URL has Ollama's default port.
func contextFix(in Input) string {
	if portOf(in.BaseURL) == "11434" {
		return "set OLLAMA_CONTEXT_LENGTH=32768"
	}
	return ""
}

// checkGit looks for git on PATH; missing is warn because undo and the
// repository map need it.
func checkGit() Result {
	name := "git"
	path, err := lookPath("git")
	if err != nil {
		return Result{Name: name, Status: StatusWarn, Detail: "git not found on PATH (undo and the repository map need it)"}
	}
	return Result{Name: name, Status: StatusOK, Detail: "git found at " + path}
}

// newChatClient builds the API client used by the chat, tool-call and
// context-discovery checks.
func newChatClient(in Input) *client.Client {
	c := client.NewClient(in.BaseURL, in.APIKey, in.Model)
	c.HTTPClient = &http.Client{Timeout: chatTimeout}
	return c
}

// validToolCall reports whether the response contains a call of the probe
// tool whose arguments parse as JSON.
func validToolCall(resp *client.ChatCompletionResponse) bool {
	if len(resp.Choices) == 0 {
		return false
	}
	tcs := resp.Choices[0].Message.ToolCalls
	if len(tcs) == 0 {
		return false
	}
	tc := tcs[0]
	if tc.Function.Name != probeTool.Function.Name {
		return false
	}
	return json.Valid([]byte(tc.Function.Arguments))
}

// normalizeModel folds "name:latest" onto "name" so both spellings match.
func normalizeModel(s string) string {
	return strings.TrimSuffix(s, ":latest")
}

// portOf returns the explicit port of baseURL, or "" when none is given.
func portOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return u.Port()
}

// errorMessage extracts the message field from an OpenAI-style error body,
// falling back to the raw body trimmed to 200 characters.
func errorMessage(body []byte) string {
	var er struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &er); err == nil && er.Error.Message != "" {
		return truncate(er.Error.Message, 200)
	}
	return truncate(strings.TrimSpace(string(body)), 200)
}

// truncate shortens s to n runes, appending an ellipsis marker when cut.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

// redact replaces every occurrence of key in s with "[key]" so the API key
// never reaches the output, even when a server error repeats it.
func redact(s, key string) string {
	if key == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "[key]")
}

// runWithCancel runs fn in a goroutine and reports whether ctx was cancelled
// before fn finished. On cancellation the returned value must not be used;
// fn keeps running until its own timeout bounds it.
func runWithCancel[T any](ctx context.Context, fn func() (T, error)) (val T, err error, cancelled bool) {
	type outcome struct {
		val T
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		v, e := fn()
		ch <- outcome{val: v, err: e}
	}()
	select {
	case o := <-ch:
		return o.val, o.err, false
	case <-ctx.Done():
		var zero T
		return zero, nil, true
	}
}

// ExitCode returns 1 when any result is a failure and 0 otherwise; warns and
// skips do not fail the run.
func ExitCode(rs []Result) int {
	for _, r := range rs {
		if r.Status == StatusFail {
			return 1
		}
	}
	return 0
}

// Render writes one aligned line per result: status, name, detail. A warn or
// fail result with a Fix gets an indented "fix: ..." line beneath it. No
// colours.
func Render(w io.Writer, rs []Result) {
	statusW, nameW := 0, 0
	for _, r := range rs {
		if len(r.Status) > statusW {
			statusW = len(r.Status)
		}
		if len(r.Name) > nameW {
			nameW = len(r.Name)
		}
	}
	prefix := statusW + 2 + nameW + 2
	for _, r := range rs {
		_, _ = fmt.Fprintf(w, "%-*s  %-*s  %s\n", statusW, r.Status, nameW, r.Name, r.Detail)
		if r.Fix != "" && (r.Status == StatusWarn || r.Status == StatusFail) {
			_, _ = fmt.Fprintf(w, "%*sfix: %s\n", prefix, "", r.Fix)
		}
	}
}
