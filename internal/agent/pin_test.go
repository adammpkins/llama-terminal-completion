package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// modelServer is a scripted chat server that also records the model field of
// every request body, so a test can tell which model a request went out as.
// Window-discovery probes (GET /models and friends) get 404 and do not
// consume scripted responses.
func modelServer(t *testing.T, responses []string) (*httptest.Server, func() []string) {
	t.Helper()
	i := 0
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if i >= len(responses) {
			t.Errorf("server received more requests than scripted (%d)", i+1)
			http.Error(w, "no more responses", http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		models = append(models, req.Model)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responses[i]))
		i++
	}))
	return srv, func() []string { return models }
}

// pinnedAgent returns a delegating parent whose delegate_task offers one
// pinned option, "fast", served by a client named "pinned-model".
func pinnedAgent(t *testing.T, parentURL, pinnedURL string) *Agent {
	t.Helper()
	a, _ := delegating(t, parentURL)
	a.Models = []ModelOption{{
		Name:    "fast",
		GoodFor: "quick lookups",
		Client:  client.NewClient(pinnedURL, "k", "pinned-model"),
	}}
	return a
}

func TestPinSendsRequestsToThePinnedModel(t *testing.T) {
	parent, parentModels := modelServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"SUB-TASK","model":"fast"}`),
		finalResp("parent done"),
	})
	defer parent.Close()
	pinned, pinnedModels := modelServer(t, []string{
		toolCallResp("s1", "list_dir", `{"path":"."}`),
		finalResp("SUB-ANSWER"),
	})
	defer pinned.Close()

	a := pinnedAgent(t, parent.URL, pinned.URL)
	out, err := a.Run(context.Background(), "PARENT-TASK")
	if err != nil || out != "parent done" {
		t.Fatalf("out %q, err %v", out, err)
	}
	if got := strings.Join(parentModels(), ","); got != "test-model,test-model" {
		t.Errorf("parent requests went out as %q, want test-model twice", got)
	}
	if got := strings.Join(pinnedModels(), ","); got != "pinned-model,pinned-model" {
		t.Errorf("pinned requests went out as %q, want pinned-model twice", got)
	}
}

// withUsage adds a token count to a scripted response.
func withUsage(resp string) string {
	return strings.Replace(resp, "{", `{"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10},`, 1)
}

func TestPinAuditRowsCarryTheRightModel(t *testing.T) {
	check := func(t *testing.T, audit []AuditEntry, rows int, subModel, subAgent string) {
		t.Helper()
		if len(audit) != rows {
			t.Fatalf("%d audit rows, want %d: %+v", len(audit), rows, audit)
		}
		byTool := map[string]AuditEntry{}
		for _, e := range audit {
			byTool[e.Tool] = e
		}
		if e := byTool["delegate_task"]; e.Model != "test-model" || e.Agent != "" {
			t.Errorf("delegate_task row: %+v", e)
		}
		if e := byTool["list_dir"]; e.Model != subModel || e.Agent != subAgent {
			t.Errorf("list_dir row: %+v", e)
		}
		if e := byTool["task_metrics"]; e.Model != "test-model" || e.Agent != "" {
			t.Errorf("task_metrics row: %+v", e)
		}
	}

	t.Run("pinned", func(t *testing.T) {
		parent, _ := modelServer(t, []string{
			withUsage(toolCallResp("p1", "delegate_task", `{"task":"SUB-TASK","model":"fast"}`)),
			finalResp("parent done"),
		})
		defer parent.Close()
		pinned, _ := modelServer(t, []string{
			toolCallResp("s1", "list_dir", `{"path":"."}`),
			withUsage(finalResp("SUB-ANSWER")),
		})
		defer pinned.Close()

		a := pinnedAgent(t, parent.URL, pinned.URL)
		var audit []AuditEntry
		a.Audit = func(e AuditEntry) { audit = append(audit, e) }
		if _, err := a.Run(context.Background(), "PARENT-TASK"); err != nil {
			t.Fatal(err)
		}
		check(t, audit, 4, "pinned-model", "subagent:fast")
		var total int
		for _, e := range audit {
			total += e.Usage.TotalTokens
			if e.Tool == "subagent_metrics" && (e.Model != "pinned-model" || e.Usage.TotalTokens == 0) {
				t.Errorf("subagent_metrics row: %+v", e)
			}
			if e.Tool == "task_metrics" && e.Usage.TotalTokens == a.Metrics.TotalTokens {
				t.Error("the parent's row claims the subagent's tokens")
			}
		}
		if total != a.Metrics.TotalTokens {
			t.Errorf("the rows add up to %d tokens, the task used %d", total, a.Metrics.TotalTokens)
		}
	})

	t.Run("unpinned", func(t *testing.T) {
		parent, _ := modelServer(t, []string{
			toolCallResp("p1", "delegate_task", `{"task":"SUB-TASK"}`),
			toolCallResp("s1", "list_dir", `{"path":"."}`),
			finalResp("SUB-ANSWER"),
			finalResp("parent done"),
		})
		defer parent.Close()

		a, _ := delegating(t, parent.URL)
		var audit []AuditEntry
		a.Audit = func(e AuditEntry) { audit = append(audit, e) }
		if _, err := a.Run(context.Background(), "PARENT-TASK"); err != nil {
			t.Fatal(err)
		}
		check(t, audit, 3, "test-model", "subagent")
	})
}

func TestPinSchemaAddsTheModelProperty(t *testing.T) {
	a, _ := newAgent(t, "http://127.0.0.1:1")
	a.Models = []ModelOption{
		{Name: "fast", GoodFor: "quick lookups"},
		{Name: "deep"},
	}
	raw := NewDelegateTool(a).Parameters()
	var s struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("parameters are not valid JSON: %v\n%s", err, raw)
	}
	if s.Type != "object" || len(s.Required) != 1 || s.Required[0] != "task" || s.AdditionalProperties == nil || *s.AdditionalProperties {
		t.Errorf("schema shape changed: %s", raw)
	}
	var model struct {
		Type        string   `json:"type"`
		Enum        []string `json:"enum"`
		Description string   `json:"description"`
	}
	if err := json.Unmarshal(s.Properties["model"], &model); err != nil {
		t.Fatalf("no model property: %v\n%s", err, raw)
	}
	if model.Type != "string" || len(model.Enum) != 2 || model.Enum[0] != "fast" || model.Enum[1] != "deep" {
		t.Errorf("model property = %+v, want string with enum [fast deep]", model)
	}
	if !strings.Contains(model.Description, "fast: quick lookups") || !strings.Contains(model.Description, "deep") {
		t.Errorf("description must pair each name with its hint: %q", model.Description)
	}
	if !strings.Contains(strings.ToLower(model.Description), "current model") {
		t.Errorf("description must say leaving model out uses the current model: %q", model.Description)
	}
	if _, ok := s.Properties["task"]; !ok {
		t.Error("the task property is gone")
	}
	if _, ok := s.Properties["write"]; !ok {
		t.Error("the write property is gone")
	}
}

func TestPinSchemaIsUnchangedWithoutModels(t *testing.T) {
	a, _ := newAgent(t, "http://127.0.0.1:1")
	want := `{
		"type": "object",
		"properties": {
			"task": {
				"type": "string",
				"description": "A complete, self-contained instruction for the subagent. It sees nothing else, so include all context it needs."
			},
			"write": {
				"type": "boolean",
				"description": "Allow the subagent to change files and run commands. Defaults to false (read-only). Each write or command is still confirmed individually."
			}
		},
		"required": ["task"],
		"additionalProperties": false
	}`
	if got := string(NewDelegateTool(a).Parameters()); got != want {
		t.Errorf("the schema without models changed:\n--- got\n%s\n--- want\n%s", got, want)
	}
}

func TestPinUnknownModelIsAnErrorThatRunsNothing(t *testing.T) {
	parent, _ := modelServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"t","model":"ghost"}`),
		finalResp("parent copes"),
	})
	defer parent.Close()
	pinned, pinnedModels := modelServer(t, nil)
	defer pinned.Close()

	a := pinnedAgent(t, parent.URL, pinned.URL)
	var rejected bool
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult && e.Tool == "delegate_task" {
			rejected = e.Err != nil
		}
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !rejected {
		t.Error("the unknown model was not rejected")
	}
	if n := len(pinnedModels()); n != 0 {
		t.Errorf("the pinned model received %d requests, want 0", n)
	}

	// Direct calls bypass schema validation: Execute itself must refuse an
	// unknown name without regard to case and name the known ones.
	_, err := NewDelegateTool(a).Execute(context.Background(), json.RawMessage(`{"task":"t","model":"GHOST"}`))
	if err == nil || !strings.Contains(err.Error(), "GHOST") || !strings.Contains(err.Error(), "fast") {
		t.Errorf("direct Execute: err = %v, want unknown-model error naming GHOST and fast", err)
	}
	plain, _ := newAgent(t, "http://127.0.0.1:1")
	if _, err := NewDelegateTool(plain).Execute(context.Background(), json.RawMessage(`{"task":"t","model":"fast"}`)); err == nil {
		t.Error("a model name on an agent without configured models must be refused")
	}
}

func TestPinAcquireHoldsTheNamedModelAroundTheRun(t *testing.T) {
	t.Run("pinned", func(t *testing.T) {
		parent, _ := modelServer(t, []string{
			toolCallResp("p1", "delegate_task", `{"task":"t","model":"fast"}`),
			finalResp("done"),
		})
		defer parent.Close()
		pinned, _ := modelServer(t, []string{finalResp("ok")})
		defer pinned.Close()

		a := pinnedAgent(t, parent.URL, pinned.URL)
		var acquired, released []string
		a.Acquire = func(_ context.Context, model string) (func(), error) {
			acquired = append(acquired, model)
			return func() { released = append(released, model) }, nil
		}
		if _, err := a.Run(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if len(acquired) != 1 || acquired[0] != "fast" || len(released) != 1 || released[0] != "fast" {
			t.Errorf("acquired %v, released %v; want [fast] for both", acquired, released)
		}
	})

	t.Run("unpinned uses the empty name", func(t *testing.T) {
		parent, _ := modelServer(t, []string{
			toolCallResp("p1", "delegate_task", `{"task":"t"}`),
			toolCallResp("s1", "list_dir", `{"path":"."}`),
			finalResp("SUB"),
			finalResp("done"),
		})
		defer parent.Close()

		a, _ := delegating(t, parent.URL)
		var acquired, released []string
		a.Acquire = func(_ context.Context, model string) (func(), error) {
			acquired = append(acquired, model)
			return func() { released = append(released, model) }, nil
		}
		if _, err := a.Run(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if len(acquired) != 1 || acquired[0] != "" || len(released) != 1 || released[0] != "" {
			t.Errorf("acquired %v, released %v; want [\"\"] for both", acquired, released)
		}
	})
}

func TestPinAcquireReleasesWhenTheSubagentFails(t *testing.T) {
	parent, _ := modelServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"t","model":"fast"}`),
		finalResp("parent copes"),
	})
	defer parent.Close()
	pinned, _ := modelServer(t, []string{
		toolCallResp("s1", "made_up", `{}`),
		toolCallResp("s2", "made_up", `{}`),
		toolCallResp("s3", "made_up", `{}`),
	})
	defer pinned.Close()

	a := pinnedAgent(t, parent.URL, pinned.URL)
	var acquired, released []string
	a.Acquire = func(_ context.Context, model string) (func(), error) {
		acquired = append(acquired, model)
		return func() { released = append(released, model) }, nil
	}
	var failed bool
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult && e.Tool == "delegate_task" {
			failed = e.Err != nil
		}
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !failed {
		t.Error("the failing subagent did not surface as a tool error")
	}
	if len(acquired) != 1 || acquired[0] != "fast" || len(released) != 1 || released[0] != "fast" {
		t.Errorf("acquired %v, released %v; want [fast] for both even on failure", acquired, released)
	}
}

func TestPinAcquireFailureRunsNothing(t *testing.T) {
	parent, _ := modelServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"t","model":"fast"}`),
		finalResp("parent copes"),
	})
	defer parent.Close()
	pinned, pinnedModels := modelServer(t, nil)
	defer pinned.Close()

	a := pinnedAgent(t, parent.URL, pinned.URL)
	a.Acquire = func(_ context.Context, _ string) (func(), error) {
		return nil, errors.New("model busy")
	}
	var reported string
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult && e.Tool == "delegate_task" {
			if e.Err == nil {
				t.Error("an acquire failure must surface as a tool error")
				return
			}
			reported = e.Err.Error()
		}
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reported, "model busy") {
		t.Errorf("the parent did not get the acquire error: %q", reported)
	}
	if n := len(pinnedModels()); n != 0 {
		t.Errorf("the subagent ran despite the acquire failure: %d requests", n)
	}
}

func TestPinDoesNotUseTheParentsWindow(t *testing.T) {
	parent, _ := modelServer(t, []string{
		toolCallResp("p1", "delegate_task", `{"task":"t","model":"fast"}`),
		finalResp("done"),
	})
	defer parent.Close()

	var probes int
	var limits []int
	pinned := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/models":
			probes++
			_, _ = w.Write([]byte(`{"data":[{"id":"pinned-model","max_model_len":7777}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/chat/completions":
			var req struct {
				MaxTokens int `json:"max_tokens"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if limits = append(limits, req.MaxTokens); len(limits) == 1 {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":900,"completion_tokens":100}}`))
				return
			}
			_, _ = w.Write([]byte(finalResp("ok")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer pinned.Close()

	a, _ := delegating(t, parent.URL)
	a.ContextWindow = 12345 // must not leak into the pinned subagent
	parentWindows := 0
	a.WindowFunc = func(context.Context) int { parentWindows++; return 999 }
	a.Models = []ModelOption{{
		Name:        "fast",
		Client:      client.NewClient(pinned.URL, "k", "pinned-model"),
		MaxTokens:   100,
		AnswerLimit: func(window int) int { return window / 7 },
	}}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(limits, []int{100, 1111}) {
		t.Errorf("answer limits %v: the pinned model must get another try with its own", limits)
	}
	if probes == 0 {
		t.Error("the pinned client never discovered its own window; the parent's was used instead")
	}
	if parentWindows != 0 {
		t.Error("the parent's WindowFunc ran for the pinned subagent")
	}
}
