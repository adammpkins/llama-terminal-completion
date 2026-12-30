package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// TestMain disables the client's inter-retry backoff so no test sleeps.
func TestMain(m *testing.M) {
	client.DisableRetryBackoffForTest()
	os.Exit(m.Run())
}

// setClock makes nowFunc advance by step on every call and restores the real
// clock when the test ends.
func setClock(t *testing.T, step time.Duration) {
	t.Helper()
	orig := nowFunc
	now := time.Unix(1_700_000_000, 0)
	nowFunc = func() time.Time {
		now = now.Add(step)
		return now
	}
	t.Cleanup(func() { nowFunc = orig })
}

// setGit replaces lookPath so the git check is independent of the host.
func setGit(t *testing.T, path string, err error) {
	t.Helper()
	orig := lookPath
	lookPath = func(name string) (string, error) {
		if name != "git" {
			t.Errorf("unexpected lookPath(%q)", name)
		}
		return path, err
	}
	t.Cleanup(func() { lookPath = orig })
}

// mockOpts configures the shared mock OpenAI-compatible server.
type mockOpts struct {
	modelIDs      []string // served at /models with 200
	noModels      bool     // /models answers 404
	unauthorized  bool     // every request answers 401
	authMessage   string   // message of the 401 body
	chatContent   string   // answer of a plain chat request
	chatStatus    int      // non-200 status for plain chat requests
	toolCallValid bool     // tool request gets a valid call of the probe tool
	toolsRejected bool     // tool request answers 400
}

// mockServer builds an httptest server speaking just enough of the
// OpenAI-compatible API for the checks.
func mockServer(t *testing.T, o mockOpts) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o.unauthorized {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, `{"error":{"message":%q}}`, o.authMessage)
			return
		}
		switch r.URL.Path {
		case "/models":
			if o.noModels {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			data := make([]client.Model, 0, len(o.modelIDs))
			for _, id := range o.modelIDs {
				data = append(data, client.Model{ID: id})
			}
			_ = json.NewEncoder(w).Encode(client.ModelsResponse{Object: "list", Data: data})
		case "/chat/completions":
			body, _ := io.ReadAll(r.Body)
			var req client.ChatCompletionRequest
			_ = json.Unmarshal(body, &req)
			isTool := len(req.Tools) > 0
			status := http.StatusOK
			if isTool && o.toolsRejected {
				status = http.StatusBadRequest
			} else if !isTool && o.chatStatus != 0 {
				status = o.chatStatus
			}
			if status != http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"mock error %d"}}`, status)
				return
			}
			msg := client.ChatMessage{Role: "assistant", Content: o.chatContent}
			if isTool && o.toolCallValid {
				msg.Content = ""
				msg.ToolCalls = []client.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: client.FunctionCall{
						Name:      "get_current_time",
						Arguments: "{}",
					},
				}}
			}
			resp := client.ChatCompletionResponse{
				ID:      "cmpl-1",
				Object:  "chat.completion",
				Model:   req.Model,
				Choices: []client.Choice{{Index: 0, Message: msg, FinishReason: "stop"}},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
}

// assertResults compares results field by field.
func assertResults(t *testing.T, rs, want []Result) {
	t.Helper()
	if len(rs) != len(want) {
		t.Fatalf("got %d results, want %d:\n%+v", len(rs), len(want), rs)
	}
	for i := range want {
		if rs[i] != want[i] {
			t.Errorf("result[%d] = %+v, want %+v", i, rs[i], want[i])
		}
	}
}

func TestRunAllGood(t *testing.T) {
	srv := mockServer(t, mockOpts{
		modelIDs:      []string{"test-model:latest"},
		chatContent:   "OK",
		toolCallValid: true,
	})
	defer srv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("base_url: http://example.invalid/v1\nmodel: test-model\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(dir, "state")

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{
		BaseURL:       srv.URL,
		Model:         "test-model",
		ContextWindow: 32768,
		ConfigPath:    cfgPath,
		StateDir:      stateDir,
	}
	var seen []Result
	rs := Run(context.Background(), in, func(r Result) { seen = append(seen, r) })

	want := []Result{
		{Name: "config", Status: StatusOK, Detail: "config file is valid at " + cfgPath},
		{Name: "state folder", Status: StatusOK, Detail: "create, write and delete succeeded in " + stateDir},
		{Name: "endpoint", Status: StatusOK, Detail: "server reachable at " + srv.URL + "/models"},
		{Name: "model", Status: StatusOK, Detail: "model test-model is available"},
		{Name: "chat", Status: StatusOK, Detail: "answered in 250ms"},
		{Name: "tool calls", Status: StatusOK, Detail: "model called get_current_time"},
		{Name: "context", Status: StatusOK, Detail: "context window is 32768 tokens"},
		{Name: "git", Status: StatusOK, Detail: "git found at /usr/bin/git"},
	}
	assertResults(t, rs, want)
	if !reflect.DeepEqual(seen, rs) {
		t.Errorf("onResult saw %+v, want the same results in order", seen)
	}
	if got := ExitCode(rs); got != 0 {
		t.Errorf("ExitCode = %d, want 0", got)
	}
}

func TestRunRefused(t *testing.T) {
	srv := mockServer(t, mockOpts{})
	url := srv.URL
	srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{BaseURL: url, Model: "test-model", StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	if len(rs) != len(checkOrder) {
		t.Fatalf("got %d results, want %d", len(rs), len(checkOrder))
	}
	if rs[0] != (Result{Name: "config", Status: StatusOK, Detail: "using defaults"}) {
		t.Errorf("config = %+v, want ok using defaults", rs[0])
	}
	if rs[1].Name != "state folder" || rs[1].Status != StatusOK {
		t.Errorf("state folder = %+v, want ok", rs[1])
	}
	if rs[2].Name != "endpoint" || rs[2].Status != StatusFail {
		t.Fatalf("endpoint = %+v, want fail", rs[2])
	}
	if !strings.HasPrefix(rs[2].Detail, "cannot connect to "+url+"/models: ") {
		t.Errorf("endpoint detail = %q, want prefix %q", rs[2].Detail, "cannot connect to "+url+"/models: ")
	}
	if rs[2].Fix != "start the server (ollama serve) or set base_url" {
		t.Errorf("endpoint fix = %q", rs[2].Fix)
	}
	for i, name := range []string{"model", "chat", "tool calls", "context"} {
		r := rs[3+i]
		if r != (Result{Name: name, Status: StatusSkip, Detail: "skipped: endpoint check failed"}) {
			t.Errorf("%s = %+v, want skip with reason", name, r)
		}
	}
	if rs[7] != (Result{Name: "git", Status: StatusOK, Detail: "git found at /usr/bin/git"}) {
		t.Errorf("git = %+v", rs[7])
	}
	if got := ExitCode(rs); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
}

func TestRun401(t *testing.T) {
	srv := mockServer(t, mockOpts{unauthorized: true, authMessage: "invalid api key"})
	defer srv.Close()

	in := Input{BaseURL: srv.URL, Model: "test-model", StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	wantEndpoint := Result{
		Name:   "endpoint",
		Status: StatusFail,
		Detail: "server rejected the credentials (HTTP 401): invalid api key",
		Fix:    "set LT_API_KEY",
	}
	if rs[2] != wantEndpoint {
		t.Errorf("endpoint = %+v, want %+v", rs[2], wantEndpoint)
	}
	for i, name := range []string{"model", "chat", "tool calls", "context"} {
		r := rs[3+i]
		if r.Status != StatusSkip || r.Detail != "skipped: endpoint check failed" {
			t.Errorf("%s = %+v, want skip with reason", name, r)
		}
	}
	if got := ExitCode(rs); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
}

func TestRunKeyInErrorBody(t *testing.T) {
	const key = "sk-test-secret-123"
	srv := mockServer(t, mockOpts{unauthorized: true, authMessage: "invalid api key " + key})
	defer srv.Close()

	in := Input{BaseURL: srv.URL, APIKey: key, Model: "test-model", StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	var all strings.Builder
	for _, r := range rs {
		all.WriteString(r.Detail)
		all.WriteString(r.Fix)
	}
	if strings.Contains(all.String(), key) {
		t.Errorf("API key leaked into output: %s", all.String())
	}
	if !strings.Contains(rs[2].Detail, "[key]") {
		t.Errorf("endpoint detail = %q, want the key replaced by [key]", rs[2].Detail)
	}
	if rs[2].Detail != "server rejected the credentials (HTTP 401): invalid api key [key]" {
		t.Errorf("endpoint detail = %q", rs[2].Detail)
	}
}

func TestRunNoModelsButChatWorks(t *testing.T) {
	srv := mockServer(t, mockOpts{noModels: true, chatContent: "OK", toolCallValid: true})
	defer srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{BaseURL: srv.URL, Model: "test-model", ContextWindow: 32768, StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	want := []Result{
		{Name: "config", Status: StatusOK, Detail: "using defaults"},
		{Name: "state folder", Status: StatusOK, Detail: "create, write and delete succeeded in " + in.StateDir},
		{
			Name:   "endpoint",
			Status: StatusWarn,
			Detail: "no /models endpoint (HTTP 404); a chat request may still work",
			Fix:    "many servers need /v1 at the end of base_url",
		},
		{Name: "model", Status: StatusSkip, Detail: "skipped: server has no /models endpoint"},
		{Name: "chat", Status: StatusOK, Detail: "answered in 250ms"},
		{Name: "tool calls", Status: StatusOK, Detail: "model called get_current_time"},
		{Name: "context", Status: StatusOK, Detail: "context window is 32768 tokens"},
		{Name: "git", Status: StatusOK, Detail: "git found at /usr/bin/git"},
	}
	assertResults(t, rs, want)
	if got := ExitCode(rs); got != 0 {
		t.Errorf("ExitCode = %d, want 0 (a warn does not fail the run)", got)
	}
}

func TestRunModelMissing(t *testing.T) {
	srv := mockServer(t, mockOpts{
		modelIDs:   []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"},
		chatStatus: http.StatusNotFound,
	})
	defer srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{BaseURL: srv.URL, Model: "test-model", ContextWindow: 32768, StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	wantModel := Result{
		Name:   "model",
		Status: StatusFail,
		Detail: "model test-model is not in the server's list (available: alpha, beta, gamma, delta, epsilon)",
	}
	if rs[3] != wantModel {
		t.Errorf("model = %+v, want %+v", rs[3], wantModel)
	}
	if rs[4] != (Result{Name: "chat", Status: StatusFail, Detail: "chat request failed in 250ms: API error (404): mock error 404"}) {
		t.Errorf("chat = %+v", rs[4])
	}
	if got := ExitCode(rs); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
}

func TestRunNoToolCalls(t *testing.T) {
	srv := mockServer(t, mockOpts{modelIDs: []string{"test-model"}, chatContent: "OK", toolCallValid: false})
	defer srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{BaseURL: srv.URL, Model: "test-model", ContextWindow: 32768, StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	wantTools := Result{
		Name:   "tool calls",
		Status: StatusFail,
		Detail: "model did not make a valid tool call",
		Fix:    "pick a model with tool support; `lt agent` cannot act without it",
	}
	if rs[5] != wantTools {
		t.Errorf("tool calls = %+v, want %+v", rs[5], wantTools)
	}
	if got := ExitCode(rs); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
}

func TestRunSmallContext(t *testing.T) {
	srv := mockServer(t, mockOpts{modelIDs: []string{"test-model"}, chatContent: "OK", toolCallValid: true})
	defer srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	in := Input{BaseURL: srv.URL, Model: "test-model", ContextWindow: 4096, StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	if rs[6] != (Result{Name: "context", Status: StatusWarn, Detail: "context window is 4096 tokens (under 8192)"}) {
		t.Errorf("context = %+v", rs[6])
	}
	if got := ExitCode(rs); got != 0 {
		t.Errorf("ExitCode = %d, want 0 (a warn does not fail the run)", got)
	}
}

func TestRunContextUnknown(t *testing.T) {
	srv := mockServer(t, mockOpts{modelIDs: []string{"test-model"}, chatContent: "OK", toolCallValid: true})
	defer srv.Close()

	setClock(t, 250*time.Millisecond)
	setGit(t, "/usr/bin/git", nil)

	// ContextWindow 0 makes the check ask the server; this mock answers none
	// of the discovery endpoints, so the window stays unknown.
	in := Input{BaseURL: srv.URL, Model: "test-model", StateDir: t.TempDir()}
	rs := Run(context.Background(), in, nil)

	if rs[6] != (Result{Name: "context", Status: StatusWarn, Detail: "context window unknown (the server did not report one)", Fix: "set context_window in the config file to the number of tokens the model takes"}) {
		t.Errorf("context = %+v", rs[6])
	}
}

func TestRunCancelledBefore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	in := Input{BaseURL: "http://127.0.0.1:1/v1", Model: "m", StateDir: t.TempDir()}
	rs := Run(ctx, in, nil)

	if len(rs) != len(checkOrder) {
		t.Fatalf("got %d results, want %d", len(rs), len(checkOrder))
	}
	for i, r := range rs {
		if r.Name != checkOrder[i] || r.Status != StatusSkip || r.Detail != "skipped: run cancelled" {
			t.Errorf("result[%d] = %+v, want skip run cancelled", i, r)
		}
	}
}

func TestRunCancelledMidFlight(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			close(started)
			<-r.Context().Done()
			http.Error(w, "too late", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	in := Input{BaseURL: srv.URL, Model: "m", StateDir: t.TempDir()}
	rs := Run(ctx, in, nil)

	if rs[0].Status != StatusOK || rs[1].Status != StatusOK {
		t.Fatalf("checks before the cancel = %+v, %+v; want ok", rs[0], rs[1])
	}
	for i := 2; i < len(rs); i++ {
		if rs[i].Name != checkOrder[i] || rs[i].Status != StatusSkip || rs[i].Detail != "skipped: run cancelled" {
			t.Errorf("result[%d] = %+v, want skip run cancelled", i, rs[i])
		}
	}
}

func TestConfigCheck(t *testing.T) {
	dir := t.TempDir()

	if r := checkConfig(Input{}); r != (Result{Name: "config", Status: StatusOK, Detail: "using defaults"}) {
		t.Errorf("empty path = %+v", r)
	}

	missing := filepath.Join(dir, "absent.yaml")
	if r := checkConfig(Input{ConfigPath: missing}); r != (Result{Name: "config", Status: StatusOK, Detail: "no config file at " + missing + "; using defaults"}) {
		t.Errorf("missing file = %+v", r)
	}

	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("base_url: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := checkConfig(Input{ConfigPath: bad})
	if r.Status != StatusFail || !strings.Contains(r.Detail, "invalid YAML in "+bad) {
		t.Errorf("invalid YAML = %+v, want fail naming the file", r)
	}

	good := filepath.Join(dir, "good.yaml")
	if err := os.WriteFile(good, []byte("base_url: http://localhost:11434/v1\nmodel: m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := checkConfig(Input{ConfigPath: good}); r != (Result{Name: "config", Status: StatusOK, Detail: "config file is valid at " + good}) {
		t.Errorf("valid file = %+v", r)
	}
}

func TestStateDir(t *testing.T) {
	if r := checkStateDir(Input{}); r != (Result{Name: "state folder", Status: StatusFail, Detail: "no state directory configured"}) {
		t.Errorf("empty dir = %+v", r)
	}

	dir := t.TempDir()
	sub := filepath.Join(dir, "state", "nested")
	if r := checkStateDir(Input{StateDir: sub}); r != (Result{Name: "state folder", Status: StatusOK, Detail: "create, write and delete succeeded in " + sub}) {
		t.Errorf("fresh dir = %+v", r)
	}
	leftover, err := filepath.Glob(filepath.Join(sub, "doctor-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftover) != 0 {
		t.Errorf("temporary file left behind: %v", leftover)
	}

	// A file where the folder should be makes the check fail.
	file := filepath.Join(dir, "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := checkStateDir(Input{StateDir: file})
	if r.Status != StatusFail || !strings.HasPrefix(r.Detail, "cannot create "+file+": ") {
		t.Errorf("blocked dir = %+v, want fail", r)
	}
}

func TestGitCheck(t *testing.T) {
	setGit(t, "/usr/bin/git", nil)
	if r := checkGit(); r != (Result{Name: "git", Status: StatusOK, Detail: "git found at /usr/bin/git"}) {
		t.Errorf("found = %+v", r)
	}

	setGit(t, "", os.ErrNotExist)
	if r := checkGit(); r != (Result{Name: "git", Status: StatusWarn, Detail: "git not found on PATH (undo and the repository map need it)"}) {
		t.Errorf("missing = %+v", r)
	}
}

func TestModelMembership(t *testing.T) {
	in := Input{BaseURL: "http://localhost:11434/v1", Model: "llama3.2"}

	if r := checkModel(in, []string{"llama3.2:latest"}, StatusOK); r.Status != StatusOK {
		t.Errorf("name matches name:latest = %+v, want ok", r)
	}
	if r := checkModel(in, []string{"llama3.2"}, StatusOK); r.Status != StatusOK {
		t.Errorf("exact match = %+v, want ok", r)
	}
	r := checkModel(in, []string{"other"}, StatusOK)
	if r.Status != StatusFail {
		t.Fatalf("missing model = %+v, want fail", r)
	}
	if r.Fix != "ollama pull llama3.2" {
		t.Errorf("fix on port 11434 = %q, want ollama pull llama3.2", r.Fix)
	}
	if r := checkModel(in, nil, StatusFail); r.Status != StatusSkip {
		t.Errorf("failed endpoint = %+v, want skip", r)
	}
	if r := checkModel(in, nil, StatusWarn); r.Status != StatusSkip {
		t.Errorf("404 endpoint = %+v, want skip", r)
	}
}

func TestPortFixes(t *testing.T) {
	if got := modelFix(Input{BaseURL: "http://localhost:11434/v1", Model: "llama3.2"}); got != "ollama pull llama3.2" {
		t.Errorf("modelFix 11434 = %q", got)
	}
	if got := modelFix(Input{BaseURL: "http://localhost:1234/v1", Model: "llama3.2"}); got != "" {
		t.Errorf("modelFix other port = %q, want empty", got)
	}
	missing := filepath.Join(t.TempDir(), "config.yaml")
	if got := modelFix(Input{BaseURL: "http://localhost:11434/v1", Model: "llama3.2", ConfigPath: missing}); got != "lt setup (or: ollama pull llama3.2)" {
		t.Errorf("modelFix without a config file = %q", got)
	}
	if got := modelFix(Input{BaseURL: "http://localhost:1234/v1", Model: "llama3.2", ConfigPath: missing}); got != "lt setup" {
		t.Errorf("modelFix without a config file, other port = %q", got)
	}
	if got := contextFix(Input{BaseURL: "http://localhost:11434"}); got != "set OLLAMA_CONTEXT_LENGTH=32768" {
		t.Errorf("contextFix 11434 = %q", got)
	}
	if got := contextFix(Input{BaseURL: "http://localhost:1234"}); got != "" {
		t.Errorf("contextFix other port = %q, want empty", got)
	}
}

func TestRedactAndTruncate(t *testing.T) {
	if got := redact("bad sk-abc here", "sk-abc"); got != "bad [key] here" {
		t.Errorf("redact = %q", got)
	}
	if got := redact("no key here", ""); got != "no key here" {
		t.Errorf("redact empty key = %q", got)
	}
	if got := truncate("abcdef", 3); got != "abc..." {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("abc", 3); got != "abc" {
		t.Errorf("truncate short = %q", got)
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		rs   []Result
		want int
	}{
		{"none", nil, 0},
		{"warn and skip only", []Result{{Status: StatusWarn}, {Status: StatusSkip}, {Status: StatusOK}}, 0},
		{"one fail", []Result{{Status: StatusOK}, {Status: StatusFail}}, 1},
	}
	for _, tc := range cases {
		if got := ExitCode(tc.rs); got != tc.want {
			t.Errorf("%s: ExitCode = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestRender(t *testing.T) {
	var buf bytes.Buffer
	rs := []Result{
		{Name: "endpoint", Status: StatusOK, Detail: "up"},
		{Name: "state folder", Status: StatusFail, Detail: "broken", Fix: "do it"},
		{Name: "context", Status: StatusWarn, Detail: "small", Fix: "raise it"},
		{Name: "git", Status: StatusSkip, Detail: "not run", Fix: "ignored"},
	}
	Render(&buf, rs)
	indent := strings.Repeat(" ", 20) // len(status) + 2 + len(name) + 2
	want := "ok    endpoint      up\n" +
		"fail  state folder  broken\n" +
		indent + "fix: do it\n" +
		"warn  context       small\n" +
		indent + "fix: raise it\n" +
		"skip  git           not run\n"
	if buf.String() != want {
		t.Errorf("Render = %q, want %q", buf.String(), want)
	}
}

func TestRunWrongPathPointsAtTheBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	got := map[string]Result{}
	for _, r := range Run(context.Background(), Input{BaseURL: srv.URL, Model: "m", StateDir: t.TempDir()}, nil) {
		got[r.Name] = r
	}
	if r := got["chat"]; r.Status != StatusFail || r.Fix != v1Fix {
		t.Errorf("chat = %+v", r)
	}
	if r := got["tool calls"]; r.Status != StatusSkip || r.Fix != "" {
		t.Errorf("tool calls = %+v, want a skip: no model answered", r)
	}
}
