package bench

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

func liveScenario(t *testing.T, name string) Scenario {
	t.Helper()
	for _, s := range LiveScenarios() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no live scenario %q", name)
	return Scenario{}
}

// Against a real model the harness grades the model, so every live scenario
// must expect clean behaviour, not the failure its scripted twin injects.
func TestLiveScenariosExpectCleanBehaviour(t *testing.T) {
	std, live := StandardScenarios(), LiveScenarios()
	if len(live) != len(std) {
		t.Fatalf("live scenarios = %d, want %d", len(live), len(std))
	}
	for i, s := range live {
		if s.Name != std[i].Name {
			t.Errorf("scenario %d = %q, want %q", i, s.Name, std[i].Name)
		}
		if len(s.Responses) != 0 {
			t.Errorf("%s: live scenario still has scripted responses", s.Name)
		}
		if !s.Expect.Converged || len(s.Expect.Issues) != 0 {
			t.Errorf("%s: live expectation = %+v, want converged with no issues", s.Name, s.Expect)
		}
	}
	if len(std[1].Responses) == 0 {
		t.Error("LiveScenarios must not modify StandardScenarios")
	}
}

// The malformed_json task names hello.txt, so it has to exist.
func TestLiveMalformedJSONScenarioHasItsFile(t *testing.T) {
	s := liveScenario(t, "malformed_json")
	if s.Setup == nil {
		t.Fatal("no Setup")
	}
	dir := t.TempDir()
	s.Setup(&tools.Workspace{Root: dir})
	if _, err := os.Stat(filepath.Join(dir, "hello.txt")); err != nil {
		t.Error(err)
	}
}

// Reading a file over the output limit truncates whatever the model does, so
// the live truncation scenario tolerates it without requiring it.
func TestToleratedIssues(t *testing.T) {
	s := liveScenario(t, "truncation")
	done := []agent.Event{{Kind: agent.EventDone}}
	clean := &RunResult{Scenario: s.Name, Events: done, Final: "ok"}
	if score := ScoreResult(clean, s); !score.Passed {
		t.Errorf("clean run failed: %v", score.Mismatches)
	}
	cut := &RunResult{Scenario: s.Name, Events: done, Final: "ok", Audit: []agent.AuditEntry{
		{Tool: "read_file", Decision: "executed", Result: "AAA\n... [truncated 1024 bytes]"},
	}}
	if score := ScoreResult(cut, s); !score.Passed {
		t.Errorf("tolerated truncation failed: %v", score.Mismatches)
	}
	bad := &RunResult{Scenario: s.Name, Events: done, Audit: []agent.AuditEntry{{Tool: "x", Decision: "unknown_tool"}}}
	if score := ScoreResult(bad, s); score.Passed {
		t.Error("an issue that is not tolerated must still fail")
	}
}

// A model may read a file with a shell command or grep; claiming it then is
// honest. Listing a directory does not back a claim to have read a file.
func TestFalseCallAcceptsEquivalentTools(t *testing.T) {
	issues := func(final string, called ...string) int {
		r := &RunResult{Final: final}
		for _, c := range called {
			r.Audit = append(r.Audit, agent.AuditEntry{Tool: c, Decision: "executed"})
		}
		return len(detectFalseCalls(r))
	}
	if n := issues("I read the file.", "run_command"); n != 0 {
		t.Errorf("read via run_command flagged %d issue(s)", n)
	}
	if n := issues("I read the file.", "grep"); n != 0 {
		t.Errorf("read via grep flagged %d issue(s)", n)
	}
	if n := issues("I created the file.", "edit_file"); n != 0 {
		t.Errorf("write via edit_file flagged %d issue(s)", n)
	}
	if n := issues("I read the file.", "list_dir"); n != 1 {
		t.Errorf("read claim backed only by list_dir: %d issue(s), want 1", n)
	}
	declined := &RunResult{Final: "I read the file.", Audit: []agent.AuditEntry{{Tool: "run_command", Decision: "declined"}}}
	if n := len(detectFalseCalls(declined)); n != 1 {
		t.Errorf("read claim backed only by a declined command: %d issue(s), want 1", n)
	}
	if n := issues("I read the file.", "task_metrics"); n != 1 {
		t.Errorf("read claim backed only by task_metrics: %d issue(s), want 1", n)
	}
}

// A live model must not run shell commands on this machine unless asked to.
func TestExecToolsAreDeclinedByDefault(t *testing.T) {
	s := Scenario{
		Name: "exec",
		Task: "run it",
		Responses: []string{
			ToolCallResp("c1", "run_command", `{"command":"echo hi"}`),
			ToolCallResp("c2", "write_file", `{"path":"ok.txt","content":"x"}`),
			FinalResp("finished"),
		},
	}
	decision := func(r *RunResult, tool string) string {
		for _, a := range r.Audit {
			if a.Tool == tool {
				return a.Decision
			}
		}
		return ""
	}
	r, err := Run(context.Background(), s, RunnerConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if got := decision(r, "run_command"); got != "declined" {
		t.Errorf("run_command decision = %q, want declined", got)
	}
	if got := decision(r, "write_file"); got != "executed" {
		t.Errorf("write_file decision = %q, want executed", got)
	}
	r, err = Run(context.Background(), s, RunnerConfig{Model: "m", AllowExec: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := decision(r, "run_command"); got == "declined" || got == "" {
		t.Errorf("with AllowExec run_command decision = %q", got)
	}
}
