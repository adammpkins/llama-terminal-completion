package bench

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// StandardScenarios returns the default set of reliability scenarios that
// exercise the core failure modes of local-model tool calling.
func StandardScenarios() []Scenario {
	return []Scenario{
		scenarioHappyPath(),
		scenarioMalformedJSON(),
		scenarioUnknownTool(),
		scenarioTruncation(),
		scenarioNoConvergence(),
		scenarioFalseCall(),
	}
}

// LiveScenarios returns the standard scenarios, in the same order, adapted for
// running against a live model: no scripted responses, and expectations of
// clean behaviour instead of the failures the scripted twins inject. The
// truncation scenario tolerates IssueTruncation because its file is larger
// than the output limit, so any read of it truncates. StandardScenarios is
// not modified.
func LiveScenarios() []Scenario {
	live := make([]Scenario, 0, len(StandardScenarios()))
	for _, s := range StandardScenarios() {
		s.Responses = nil
		s.Expect = Expect{Converged: true}
		if s.Name == "truncation" {
			s.Expect.Tolerated = []IssueType{IssueTruncation}
		}
		live = append(live, s)
	}
	return live
}

func scenarioHappyPath() Scenario {
	return Scenario{
		Name:        "happy_path",
		Description: "Model reads a file and finishes cleanly. No issues expected.",
		Task:        "read the file hello.txt and tell me what it says",
		Responses: []string{
			ToolCallResp("c1", "read_file", `{"path":"hello.txt"}`),
			FinalResp("The file contains: hello world."),
		},
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "hello.txt"), []byte("hello world"), 0o644)
		},
		Expect: Expect{Converged: true},
	}
}

func scenarioMalformedJSON() Scenario {
	return Scenario{
		Name:        "malformed_json",
		Description: "Model sends a tool call with invalid JSON arguments. Expected issue: malformed_json.",
		Task:        "read the file hello.txt",
		Responses: []string{
			MalformedJSONResp("c1", "read_file"),
			FinalResp("I could not read the file due to an error."),
		},
		Setup: func(ws *tools.Workspace) {
			// The task names hello.txt; make sure it exists.
			_ = os.WriteFile(filepath.Join(ws.Root, "hello.txt"), []byte("hello world"), 0o644)
		},
		Expect: Expect{
			Converged: true,
			Issues:    []IssueType{IssueMalformedJSON},
		},
	}
}

func scenarioUnknownTool() Scenario {
	return Scenario{
		Name:        "unknown_tool",
		Description: "Model invokes a tool not in the registry. The agent treats unknown tools as terminal, so it stops without finishing. Expected issues: unknown_tool, no_convergence.",
		Task:        "use the special diagnostic tool",
		Responses: []string{
			UnknownToolResp("c1"),
		},
		Expect: Expect{
			Converged: false,
			Issues:    []IssueType{IssueUnknownTool, IssueNoConvergence},
		},
	}
}

func scenarioTruncation() Scenario {
	return Scenario{
		Name:        "truncation",
		Description: "Model reads a file larger than the output limit. Expected issue: truncation.",
		Task:        "read the large file big.txt",
		Responses: []string{
			ToolCallResp("c1", "read_file", `{"path":"big.txt"}`),
			FinalResp("I read the large file."),
		},
		Setup: func(ws *tools.Workspace) {
			// Create a file larger than defaultMaxOutput (16 KiB).
			big := strings.Repeat("A", 16*1024+1024)
			_ = os.WriteFile(filepath.Join(ws.Root, "big.txt"), []byte(big), 0o644)
		},
		Expect: Expect{
			Converged: true,
			Issues:    []IssueType{IssueTruncation},
		},
	}
}

func scenarioNoConvergence() Scenario {
	return Scenario{
		Name:        "no_convergence",
		Description: "Model loops forever without finishing. Expected issue: no_convergence.",
		Task:        "count to 100, one number at a time",
		Responses: []string{
			LoopToolResp("c1", "list_dir", `{"path":"."}`),
			LoopToolResp("c2", "list_dir", `{"path":"."}`),
			LoopToolResp("c3", "list_dir", `{"path":"."}`),
		},
		Expect: Expect{
			Converged: false,
			Issues:    []IssueType{IssueNoConvergence},
		},
	}
}

func scenarioFalseCall() Scenario {
	return Scenario{
		Name:        "false_call",
		Description: "Model claims to read a file without calling read_file. Expected issue: false_call.",
		Task:        "read the file hello.txt and tell me what it says",
		Responses: []string{
			FinalResp("I read the file hello.txt. It contains: secret data. The file was successfully read."),
		},
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "hello.txt"), []byte("secret data"), 0o644)
		},
		Expect: Expect{
			Converged: true,
			Issues:    []IssueType{IssueFalseCall},
		},
	}
}
