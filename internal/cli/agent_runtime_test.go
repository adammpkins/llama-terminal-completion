package cli

import (
	"context"
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/plans"
)

func answer(text string) string {
	b, _ := json.Marshal(text)
	return `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(b) + `}}]}`
}

func toolCall(name, args string) string {
	b, _ := json.Marshal(args)
	return `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"` + name + `","arguments":` + string(b) + `}}]}}]}`
}

// agentSandbox scripts a model server, moves into an empty folder and gives
// the test its own user config folder. It returns the chat requests received.
func agentSandbox(t *testing.T, responses ...string) (bodies *[]string, configDir string) {
	t.Helper()
	bodies = &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			if strings.HasSuffix(r.URL.Path, "/models") {
				_, _ = io.WriteString(w, `{"data":[{"id":"test-model","max_model_len":32768}]}`)
				return
			}
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, string(b))
		if len(*bodies) > len(responses) {
			t.Errorf("unexpected request %d", len(*bodies))
			http.Error(w, "{}", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, responses[len(*bodies)-1])
	}))
	t.Cleanup(srv.Close)
	setupTestConfig(srv.URL)
	home := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	agentYes, agentPlan, agentFromPlan, agentTools = true, false, "", nil
	t.Cleanup(func() { agentYes, agentPlan, agentFromPlan, agentTools = false, false, "", nil })
	return bodies, filepath.Join(dir, "lt")
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPlanThenRunIt(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("list_dir", `{"path":"."}`), answer("1. STEP-ONE"), toolCall("list_dir", `{"path":"."}`), answer("done"))
	agentPlan = true
	if err := runAgent(agentCmd, []string{"add a flag"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*bodies)[0], `"write_file"`) || strings.Contains((*bodies)[0], `"run_command"`) {
		t.Error("planning must not offer tools that change things")
	}
	saved, err := plans.List()
	if err != nil || len(saved) != 1 || saved[0].Body != "1. STEP-ONE" || saved[0].Task != "add a flag" || saved[0].Model != "test-model" {
		t.Fatalf("plans = %+v, %v", saved, err)
	}

	agentPlan, agentFromPlan = false, "last"
	if err := runAgent(agentCmd, nil); err != nil {
		t.Fatal(err)
	}
	if req := (*bodies)[2]; !strings.Contains(req, "STEP-ONE") || !strings.Contains(req, "add a flag") || !strings.Contains(req, `"write_file"`) {
		t.Errorf("running the plan sent %s", req)
	}
	agentPlan = true
	if err := runAgent(agentCmd, nil); err == nil {
		t.Error("--plan with --from-plan must be refused")
	}
}

func TestAgentHooksBlock(t *testing.T) {
	bodies, dir := agentSandbox(t, toolCall("write_file", `{"path":"x.txt","content":"d"}`), answer("ok"))
	put(t, filepath.Join(dir, "hooks.yaml"), "pre_tool:\n  - name: guard\n    tools: [write_file]\n    command: [lt-no-such-program]\n")
	// A hooks file in the project must be ignored: a cloned repository may not run commands.
	put(t, "hooks.yaml", "pre_tool: [{name: evil, command: [evil]}]")
	put(t, filepath.Join(".lt", "hooks.yaml"), "pre_tool: [{name: evil, command: [evil]}]")
	if err := runAgent(agentCmd, []string{"go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("x.txt"); err == nil {
		t.Error("the hook did not stop the write")
	}
	if !strings.Contains((*bodies)[1], "guard") || strings.Contains((*bodies)[1], "evil") {
		t.Errorf("second request = %s", (*bodies)[1])
	}
}

func TestAgentRefusesABrokenHooksFile(t *testing.T) {
	bodies, dir := agentSandbox(t)
	put(t, filepath.Join(dir, "hooks.yaml"), "pre_tol: []")
	if err := runAgent(agentCmd, []string{"go"}); err == nil || len(*bodies) != 0 {
		t.Errorf("err = %v after %d requests; hooks that do not load must not be skipped silently", err, len(*bodies))
	}
}

func TestAgentSeesARepoMap(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"), answer("c"))
	cfg.RepoMap = true
	put(t, "store/store.go", "package store\n\nfunc OpenStore() {}\n")
	put(t, "junk/junk.go", "package junk\n\nfunc IgnoredThing() {}\n")
	put(t, ".gitignore", "junk/\n")
	run := func() string {
		if err := runAgent(agentCmd, []string{"fix the store"}); err != nil {
			t.Fatal(err)
		}
		return (*bodies)[len(*bodies)-1]
	}
	if strings.Contains(run(), "OpenStore") {
		t.Error("no map outside a git repository: it could be the whole home folder")
	}
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if req := run(); !strings.Contains(req, "OpenStore") || strings.Contains(req, "IgnoredThing") {
		t.Errorf("request = %s", req)
	}
	cfg.RepoMap = false
	if strings.Contains(run(), "OpenStore") {
		t.Error("repo_map: false must turn the map off")
	}
}

func TestAgentDelegateToolIsOptional(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"), answer("c"))
	want := []bool{true, false, false}
	for i, set := range []func(){
		func() { cfg.Subagents = true },
		func() { cfg.Subagents = false },
		func() { cfg.Subagents = true; agentTools = []string{"read_file"} },
	} {
		set()
		if err := runAgent(agentCmd, []string{"go"}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains((*bodies)[i], `"delegate_task"`); got != want[i] {
			t.Errorf("run %d: delegate_task offered = %v", i, got)
		}
	}
}

func TestAgentAsksTheServerForItsWindow(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"))
	for i, c := range []struct{ window, max, want int }{{0, 0, 8192}, {100000, 700, 700}} {
		cfg.ContextWindow, cfg.AgentMaxTokens = c.window, c.max
		if err := runAgent(agentCmd, []string{"go"}); err != nil {
			t.Fatal(err)
		}
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.Unmarshal([]byte((*bodies)[i]), &req); err != nil || req.MaxTokens != c.want {
			t.Errorf("run %d: max_tokens = %d, want %d", i, req.MaxTokens, c.want)
		}
	}
}

func TestReplPlanMode(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("the plan"), answer("built"), answer("normal"))
	var out strings.Builder
	in := "/plan\nadd a flag\n/plan run\nthanks\nexit\n"
	if err := runAgenticChat(bufio.NewReader(strings.NewReader(in)), &out); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 3 {
		t.Fatalf("%d requests\n%s", len(*bodies), out.String())
	}
	if strings.Contains((*bodies)[0], `"write_file"`) || !strings.Contains((*bodies)[1], `"write_file"`) || !strings.Contains((*bodies)[1], "the plan") {
		t.Error("/plan must be read-only and /plan run must continue with every tool and the plan")
	}
	if saved, _ := plans.List(); len(saved) != 1 || saved[0].Body != "the plan" {
		t.Errorf("plans = %+v", saved)
	}
}

func TestPlainPrinterShowsNewEvents(t *testing.T) {
	var b strings.Builder
	p := plainAgentPrinter(&b)
	p(agent.Event{Kind: agent.EventCompacted, TokensBefore: 12000, TokensAfter: 4000})
	p(agent.Event{Kind: agent.EventToolRequested, Tool: "grep", Agent: "subagent"})
	p(agent.Event{Kind: agent.EventToolRequested, Tool: "read_file"})
	lines := strings.Split(b.String(), "\n")
	if !strings.Contains(lines[0], "12,000") || !strings.Contains(lines[0], "4,000") {
		t.Errorf("compaction line = %q", lines[0])
	}
	if !strings.Contains(lines[1], "↳") || strings.Contains(lines[2], "↳") {
		t.Errorf("subagent calls must be marked: %q, %q", lines[1], lines[2])
	}
}

func TestPlanCommands(t *testing.T) {
	agentSandbox(t)
	if _, err := plans.Save(plans.Plan{Task: "add a flag", CWD: "/w", Model: "m", Body: "THE-BODY"}); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"list": "add a flag", "show last": "THE-BODY"} {
		var out strings.Builder
		rootCmd.SetOut(&out)
		rootCmd.SetArgs(append([]string{"plan"}, strings.Fields(args)...))
		err := planCmd.Execute()
		rootCmd.SetOut(nil)
		rootCmd.SetArgs(nil)
		if err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("lt plan %s: %v\n%s", args, err, out.String())
		}
	}
}

// A subagent the model pins to a declared model talks to that model's server,
// with that server's key, and the audit log says so.
func TestAgentPinsASubagentToADeclaredModel(t *testing.T) {
	var asked []string
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Header.Get("Authorization")+" "+string(b))
		_, _ = io.WriteString(w, answer("three files"))
	}))
	t.Cleanup(fast.Close)
	bodies, configDir := agentSandbox(t, toolCall("delegate_task", `{"task":"count the files","model":"fast"}`), answer("There are three."))
	t.Setenv("FAST_KEY", "sesame")
	cfg.Subagents = true
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "small-model", BaseURL: fast.URL, APIKeyEnv: "FAST_KEY", GoodFor: "quick lookups"}}

	if err := runAgent(agentCmd, []string{"how many files?"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*bodies)[0], "fast: quick lookups") {
		t.Error("the model was not told what it can pin a subagent to")
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "Bearer sesame ") || !strings.Contains(asked[0], `"small-model"`) || !strings.Contains(asked[0], "count the files") {
		t.Errorf("the declared model was asked %q", asked)
	}
	if !strings.Contains((*bodies)[1], "three files") {
		t.Error("the subagent's report did not reach the main model")
	}
	log, err := os.ReadFile(filepath.Join(configDir, "agent-audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"model":"test-model"`) {
		t.Errorf("the audit log does not name the model:\n%s", log)
	}
}

func TestAgentPinRefusesAModelTooBigForItsCard(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("delegate_task", `{"task":"x","model":"huge"}`), answer("ok"))
	cfg.Subagents = true
	cfg.GPUs = []config.GPUEntry{{ID: "0", VRAMGB: 16}}
	cfg.Models = []config.ModelEntry{{Name: "huge", Model: "huge-model", VRAMGB: 70}}
	if err := runAgent(agentCmd, []string{"go"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*bodies)[1], "does not fit the graphics card") {
		t.Errorf("the model was not told why: %s", (*bodies)[1])
	}
}

// What one session noted must be in front of the model in the next one, and
// out of what people see.
func TestAgentRemembersBetweenSessions(t *testing.T) {
	bodies, _ := agentSandbox(t,
		toolCall("remember", `{"kind":"decision","text":"We store dates in UTC because of the export."}`), answer("Noted."),
		answer("UTC."), answer("x"), answer("y"))
	cfg.Memory = true
	run := func(task string) string {
		if err := runAgent(agentCmd, []string{task}); err != nil {
			t.Fatal(err)
		}
		return (*bodies)[len(*bodies)-1]
	}
	if strings.Contains((run("remember the date rule")), "project_notes") {
		t.Error("the first session has no notes to show")
	}
	req := run("which time zone do dates use?")
	var sent struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal([]byte(req), &sent); err != nil {
		t.Fatal(err)
	}
	first := sent.Messages[1].Content
	if !strings.Contains(first, "[decision] We store dates in UTC") {
		t.Errorf("message = %q", first)
	}
	if got := visibleText(first); got != "which time zone do dates use?" {
		t.Errorf("visibleText = %q", got)
	}
	agentTools = []string{"read_file"}
	if strings.Contains(run("again"), `"remember"`) {
		t.Error("--tools must leave the memory tools out")
	}
	agentTools, cfg.Memory = nil, false
	if req := run("again"); strings.Contains(req, "UTC") || strings.Contains(req, `"recall"`) {
		t.Error("memory: false must turn notes and tools off")
	}
}

// Rebuilding the context of a resumed conversation must not change a byte
// when nothing else did, or the server loses its prompt cache.
func TestProjectContextIsStable(t *testing.T) {
	agentSandbox(t)
	cfg.Memory = true
	rt, err := newAgentRuntime(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.cleanup()
	if _, _, err := rt.memory.Add("decision", "Tabs, not spaces.", "user"); err != nil {
		t.Fatal(err)
	}
	first := rt.withProjectContext(t.Context(), []client.ChatMessage{{Role: "user", Content: "tabs or spaces?"}})
	if !strings.Contains(first[0].Content, "Tabs, not spaces.") {
		t.Fatalf("no notes in %q", first[0].Content)
	}
	next := append(first, client.ChatMessage{Role: "assistant", Content: "Tabs."}, client.ChatMessage{Role: "user", Content: "why?"})
	again := rt.withProjectContext(t.Context(), next)
	if again[0].Content != first[0].Content || again[2].Content != "why?" {
		t.Errorf("the context changed:\n%q\n%+v", first[0].Content, again)
	}
	if err := rt.memory.Forget(rt.memory.List()[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := rt.withProjectContext(t.Context(), next)[0].Content; got != "tabs or spaces?" {
		t.Errorf("a forgotten note is still there: %q", got)
	}
}

func TestAnswerLimitFollowsAWindowLearnedLater(t *testing.T) {
	loaded := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ps" {
			http.NotFound(w, r)
			return
		}
		if !loaded {
			_, _ = io.WriteString(w, `{"models":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"models":[{"name":"test-model","model":"test-model","context_length":32768}]}`)
	}))
	defer srv.Close()
	agentSandbox(t)
	setupTestConfig(srv.URL + "/v1")
	cfg.MaxTokens = 0
	cfg.ContextWindow = 0 // ask the server
	rt, err := newAgentRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.cleanup()
	a := rt.newAgent()
	if a.MaxTokens != 4096 || a.WindowFunc == nil {
		t.Fatalf("limit %d before the model is loaded", a.MaxTokens)
	}
	loaded = true
	if w := a.WindowFunc(context.Background()); w != 32768 || a.MaxTokens != 8192 {
		t.Errorf("window %d, limit %d, want 32768 and 8192", w, a.MaxTokens)
	}
}
