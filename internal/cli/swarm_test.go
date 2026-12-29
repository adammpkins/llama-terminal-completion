package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

// swarmModel is a scripted model server that keeps what it was asked.
type swarmModel struct {
	url    string
	mu     sync.Mutex
	bodies []string
}

func (m *swarmModel) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies...)
}

func newSwarmModel(t *testing.T, reply func(n int, body string) string) *swarmModel {
	t.Helper()
	m := &swarmModel{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			_, _ = io.WriteString(w, `{"data":[{"id":"m","max_model_len":32768}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.bodies = append(m.bodies, string(b))
		n := len(m.bodies)
		m.mu.Unlock()
		if a := reply(n, string(b)); a != "" {
			_, _ = io.WriteString(w, a)
			return
		}
		http.Error(w, `{"error":{"message":"out of memory"}}`, http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func says(texts ...string) func(int, string) string {
	return func(n int, _ string) string { return texts[min(n, len(texts))-1] }
}

// judges answers as a judge that likes the candidate holding want.
func judges(want string) func(int, string) string {
	return func(_ int, body string) string {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal([]byte(body), &req)
		a, b, _ := strings.Cut(req.Messages[1].Content, "Candidate B:")
		_, a, _ = strings.Cut(a, "Candidate A:")
		if strings.Contains(a, want) && !strings.Contains(b, want) {
			return answer(`{"scores":{"A":9,"B":3},"winner":"A","reason":"it is right"}`)
		}
		return answer(`{"scores":{"A":3,"B":9},"winner":"B","reason":"it is right"}`)
	}
}

// swarmSandbox declares the models fast and smart; the default model judges.
func swarmSandbox(t *testing.T, fast, smart, judge func(int, string) string) (f, s, j *swarmModel) {
	t.Helper()
	agentSandbox(t)
	f, s, j = newSwarmModel(t, fast), newSwarmModel(t, smart), newSwarmModel(t, judge)
	cfg.BaseURL = j.url
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "m-fast", BaseURL: f.url}, {Name: "smart", Model: "m-smart", BaseURL: s.url}}
	cache := t.TempDir()
	userCacheDirFunc = func() (string, error) { return cache, nil }
	t.Cleanup(func() { userCacheDirFunc = os.UserCacheDir; swarmOpts = swarmOptions{} })
	return f, s, j
}

func runSwarmTest(t *testing.T, opts swarmOptions, task string) (out, log string, err error) {
	t.Helper()
	swarmOpts = opts
	var o, l strings.Builder
	swarmCmd.SetOut(&o)
	swarmCmd.SetErr(&l)
	defer func() { swarmCmd.SetOut(nil); swarmCmd.SetErr(nil) }()
	err = runSwarm(swarmCmd, []string{task})
	return o.String(), l.String(), err
}

// swarmRepo makes the current folder a repository with one commit.
func swarmRepo(t *testing.T) {
	t.Helper()
	git(t, "init", "-q")
	git(t, "config", "user.name", "T")
	git(t, "config", "user.email", "t@example.com")
	put(t, "sum.txt", "one\ntwo\nthree\n")
	put(t, filepath.Join("sub", "x.txt"), "x\n")
	git(t, "add", "-A")
	git(t, "commit", "-qm", "start")
}

func git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// noTreesLeft fails when a run left a worktree or a branch behind.
func noTreesLeft(t *testing.T) {
	t.Helper()
	if n := strings.Count(git(t, "worktree", "list", "--porcelain"), "worktree "); n != 1 {
		t.Errorf("%d worktrees are left", n)
	}
	if b := git(t, "branch", "--list", "lt/*"); b != "" {
		t.Errorf("branches are left: %s", b)
	}
}

func TestSwarmJudgePicksTheBest(t *testing.T) {
	fast, smart, judge := swarmSandbox(t, says(answer("WRONG-ANSWER")), says(answer("RIGHT-ANSWER")), judges("RIGHT-ANSWER"))
	put(t, "AGENTS.md", "HOUSE-RULES")
	out, log, err := runSwarmTest(t, swarmOptions{}, "THE-TASK")
	if err != nil {
		t.Fatal(err)
	}
	if out != "RIGHT-ANSWER\n" {
		t.Errorf("stdout = %q", out)
	}
	for _, want := range []string{"Best: smart. it is right", "model ", "waited"} {
		if !strings.Contains(log, want) {
			t.Errorf("stderr lacks %q:\n%s", want, log)
		}
	}
	for _, line := range strings.Split(log, "\n") {
		f := strings.Fields(line)
		if len(f) == 6 && (f[0] == "fast" && f[4] != "3" || f[0] == "smart" && f[4] != "9") {
			t.Errorf("wrong score in %q", line)
		}
	}
	if len(judge.asked()) != 1 {
		t.Errorf("the judge was asked %d times", len(judge.asked()))
	}
	for _, m := range []*swarmModel{fast, smart} {
		body := strings.Join(m.asked(), "")
		if !strings.Contains(body, "THE-TASK") || !strings.Contains(body, "HOUSE-RULES") || !strings.Contains(body, `"read_file"`) {
			t.Errorf("request = %s", body)
		}
		for _, tool := range []string{`"write_file"`, `"edit_file"`, `"run_command"`, `"delegate_task"`} {
			if strings.Contains(body, tool) {
				t.Errorf("a read-only run offers %s", tool)
			}
		}
	}
	data, _ := os.ReadFile(auditLogPath())
	if !strings.Contains(string(data), `"swarm:fast"`) || !strings.Contains(string(data), `"swarm:smart"`) {
		t.Errorf("audit log = %s", data)
	}
}

func TestSwarmOneFailureDoesNotStopTheOther(t *testing.T) {
	_, _, judge := swarmSandbox(t, says(""), says(answer("STILL-HERE")), says(""))
	out, log, err := runSwarmTest(t, swarmOptions{}, "task")
	if err != nil || out != "STILL-HERE\n" || !strings.Contains(log, "out of memory") {
		t.Errorf("out = %q, err = %v, log = %s", out, err, log)
	}
	if len(judge.asked()) != 0 {
		t.Error("a judge was asked about a single answer")
	}
}

func TestSwarmNobodyAnswers(t *testing.T) {
	swarmSandbox(t, says(""), says(answer(" ")), says(""))
	if _, _, err := runSwarmTest(t, swarmOptions{}, "task"); err == nil {
		t.Error("no usable answer is not an error")
	}
	if _, _, err := runSwarmTest(t, swarmOptions{noJudge: true}, "task"); err == nil {
		t.Error("no usable answer is not an error with --no-judge")
	}
}

func TestSwarmJudgeFails(t *testing.T) {
	swarmSandbox(t, says(answer("ONE")), says(answer("TWO")), says(""))
	out, _, err := runSwarmTest(t, swarmOptions{}, "task")
	if err == nil || !strings.Contains(err.Error(), "the judge failed") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(out, "== fast ==\nONE") || !strings.Contains(out, "== smart ==\nTWO") {
		t.Errorf("the answers are lost: %q", out)
	}
}

func TestSwarmSameModelTwice(t *testing.T) {
	fast, _, _ := swarmSandbox(t, says(answer("A1"), answer("A2")), says(""), says(""))
	out, _, err := runSwarmTest(t, swarmOptions{models: []string{"fast", "FAST"}, noJudge: true}, "task")
	if err != nil || !strings.Contains(out, "== fast#1 ==") || !strings.Contains(out, "== fast#2 ==") || len(fast.asked()) != 2 {
		t.Errorf("out = %q, err = %v", out, err)
	}
}

func TestSwarmRefusals(t *testing.T) {
	swarmSandbox(t, says(""), says(""), says(""))
	for _, opts := range []swarmOptions{
		{judge: "fast", noJudge: true}, {models: []string{"nope"}}, {judge: "nope"},
	} {
		if _, _, err := runSwarmTest(t, opts, "task"); err == nil {
			t.Errorf("%+v was accepted", opts)
		}
	}
}

// Ollama tells the window of a model only once it is loaded.
func TestSwarmJudgeCutOffAsksAgainWithTheRealLimit(t *testing.T) {
	swarmSandbox(t, says(answer("ONE")), says(answer("TWO")), says(""))
	var mu sync.Mutex
	var limits []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			if len(limits) > 0 {
				_, _ = io.WriteString(w, `{"data":[{"id":"`+cfg.Model+`","max_model_len":32768}]}`)
			}
			return
		}
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		limits = append(limits, req.MaxTokens)
		if req.MaxTokens < 8192 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}]}`)
			return
		}
		_, _ = io.WriteString(w, answer(`{"scores":{"A":9,"B":3},"winner":"A","reason":"clear"}`))
	}))
	t.Cleanup(srv.Close)
	cfg.BaseURL, cfg.Model = srv.URL, "m-judge"
	cfg.MaxTokens, cfg.AgentMaxTokens, cfg.ContextWindow = 0, 0, 0
	_, log, err := runSwarmTest(t, swarmOptions{}, "task")
	if err != nil || strings.Contains(log, "no usable") || !slices.Equal(limits, []int{4096, 8192}) {
		t.Errorf("err = %v, limits = %v, log = %q", err, limits, log)
	}
}
