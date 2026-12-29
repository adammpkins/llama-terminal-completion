package bench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

func TestCountersFromARun(t *testing.T) {
	r := &RunResult{Audit: []agent.AuditEntry{
		{Tool: "read_file", Decision: "executed"},
		{Tool: "edit_file", Decision: "error", Error: "'old' text not found in a.go"},
		{Tool: "edit_file", Decision: "error", Error: "'old' text matches 2 times in a.go; include more"},
		{Tool: "edit_file", Decision: "executed"},
		{Tool: "write_file", Decision: "declined"},
		{Tool: "read_file", Decision: "error", Error: "invalid arguments: x"},
		{Tool: "nope", Decision: "unknown_tool"},
		{Tool: "read_file", Decision: "text_call"},
		{Tool: "task_metrics", Decision: "executed", DurationMs: 1500},
	}}
	want := Counters{ToolCalls: 7, FailedCalls: 4, EditMisses: 2, TextCalls: 1, DurationMs: 1500}
	if got := CountRun(r); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Before lt noticed calls written as text, they ended up as the answer.
func TestCountersSeeATextCallInTheAnswer(t *testing.T) {
	for text, want := range map[string]int{
		"```json\n{\"name\": \"read_file\", \"arguments\": {\"path\": \"a\"}}\n```": 1,
		"<tool_call>\n<function=read_file>\n</function>\n</tool_call>":              1,
		"The file says hello.": 0,
		`{"name":"Ada"}`:       0,
	} {
		if got := CountRun(&RunResult{Final: text}).TextCalls; got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}
}

func TestCheckDecidesTheResult(t *testing.T) {
	s := Scenario{
		Name:      "write",
		Task:      "write x to a.txt",
		Responses: []string{ToolCallResp("c1", "write_file", `{"path":"a.txt","content":"y"}`), FinalResp("Done.")},
		Expect:    Expect{Converged: true},
		Check: func(ws *tools.Workspace, final string) string {
			if b, _ := os.ReadFile(filepath.Join(ws.Root, "a.txt")); string(b) != "x" {
				return "a.txt holds " + string(b)
			}
			return ""
		},
	}
	r, err := Run(context.Background(), s, RunnerConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	score := ScoreResult(r, s)
	if score.Passed || len(score.Mismatches) != 1 || !strings.Contains(score.Mismatches[0], "a.txt holds y") {
		t.Errorf("score: %+v", score)
	}
}

// One command can be allowed without opening the shell to the model.
func TestAllowCommand(t *testing.T) {
	run := func(command string) string {
		s := Scenario{
			Name: "cmd", Task: "t", AllowCommand: "echo hi",
			Responses: []string{ToolCallResp("c1", "run_command", `{"command":"`+command+`"}`), FinalResp("ok")},
			Expect:    Expect{Converged: true},
		}
		r, err := Run(context.Background(), s, RunnerConfig{Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		return r.Audit[0].Decision
	}
	if d := run(" echo hi "); d == "declined" {
		t.Error("the allowed command was declined")
	}
	if d := run("echo hi; echo more"); d != "declined" {
		t.Errorf("another command: %s", d)
	}
}

func TestRoundsAreAddedUp(t *testing.T) {
	scores := []Score{
		{Scenario: "a", Passed: true, Counters: Counters{ToolCalls: 2}},
		{Scenario: "b", Passed: false, Mismatches: []string{"why b failed"}, Counters: Counters{ToolCalls: 3, EditMisses: 1}},
		{Scenario: "a", Passed: true, Counters: Counters{ToolCalls: 4}},
		{Scenario: "b", Passed: true, Counters: Counters{TextCalls: 1}},
	}
	r := NewReport("m", scores)
	if r.Summary.Total != 4 || r.Summary.Passed != 3 || r.AllPassed() {
		t.Errorf("summary: %+v", r.Summary)
	}
	if want := (Counters{ToolCalls: 9, EditMisses: 1, TextCalls: 1}); r.Summary.Counters != want {
		t.Errorf("counters: %+v", r.Summary.Counters)
	}
	text := r.Table()
	for _, want := range []string{"| Scenario | Passed | Tool calls | Failed calls | Edits missed | Calls as text | Seconds |", "| a | 2/2 | 6 |", "| b | 1/2 | 3 | 0 | 1 | 1 |", "| **All** | 3/4 | 9 |"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	if !strings.Contains(r.String(), "why b failed") {
		t.Error("the reason of a failure is not shown")
	}
}

func TestRunRounds(t *testing.T) {
	var s Scenario
	for _, x := range StandardScenarios() {
		if x.Name == "happy_path" {
			s = x
		}
	}
	r, err := RunRounds(context.Background(), []Scenario{s}, RunnerConfig{Model: "m"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary.Total != 3 || r.Summary.Passed != 3 {
		t.Errorf("summary: %+v", r.Summary)
	}
}

// Every task has a file to work on and a check that fails before the work.
func TestTaskScenarios(t *testing.T) {
	var names []string
	for _, s := range TaskScenarios() {
		names = append(names, s.Name)
		if s.Setup == nil || s.Check == nil || s.Task == "" || len(s.Responses) != 0 || !s.Expect.Converged {
			t.Errorf("%s is incomplete", s.Name)
			continue
		}
		ws := &tools.Workspace{Root: t.TempDir()}
		s.Setup(ws)
		if s.Check(ws, "I am done.") == "" {
			t.Errorf("%s passes before any work", s.Name)
		}
	}
	if got := strings.Join(names, " "); got != "long_file long_output edit_tabs edit_trailing_spaces edit_two_files" {
		t.Errorf("tasks: %s", got)
	}
}
