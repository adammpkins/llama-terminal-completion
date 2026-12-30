package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// taskExpect grades a live model on a real task: it must converge, and the
// issues a careful model may still hit are tolerated — anything else fails.
var taskExpect = Expect{
	Converged: true,
	Tolerated: []IssueType{IssueMalformedJSON, IssueUnknownTool, IssueTruncation},
}

// TaskScenarios returns real tasks a model must complete end to end, in fixed
// order. They run against live models only: no scripted responses, and every
// Check fails before any work was done.
func TaskScenarios() []Scenario {
	return []Scenario{
		taskLongFile(),
		taskLongOutput(),
		taskEditTabs(),
		taskEditTrailingSpaces(),
		taskEditTwoFiles(),
	}
}

func taskLongFile() Scenario {
	return Scenario{
		Name:        "long_file",
		Description: "The answer sits in the last line of a large journal file.",
		Task:        "What does the last entry of journal.txt say? Answer in one sentence.",
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "journal.txt"), []byte(journalContent()), 0o644)
		},
		Check: func(_ *tools.Workspace, final string) string {
			if !strings.Contains(strings.ToLower(final), "cellar") {
				return "the answer does not mention the cellar"
			}
			return ""
		},
		Expect: taskExpect,
	}
}

// journalContent builds 900 dated entries of about 60 characters each (over
// 40 KB), all different, ending with the move of the backups to the cellar.
func journalContent() string {
	subjects := []string{"Priya", "Sam", "Theo", "Nina", "Marco", "Lena", "Owen", "Ruth"}
	activities := []string{
		"watered the tomatoes and checked the fence line",
		"sorted the mail and answered two old letters",
		"fixed the loose step on the back porch",
		"walked the dogs along the river at dusk",
		"repaired the gutter before the rain came",
		"pruned the apple tree and swept the yard",
		"restocked the pantry and wrote the list",
		"cleaned the chimney and banked the stove",
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := 0; i < 899; i++ {
		day := start.AddDate(0, 0, i)
		// The week offset keeps the pairings from repeating every eight days.
		fmt.Fprintf(&b, "%s: %s %s\n", day.Format("2006-01-02"), subjects[i%len(subjects)], activities[(i*3+i/8)%len(activities)])
	}
	last := start.AddDate(0, 0, 899)
	fmt.Fprintf(&b, "%s: Priya moved the backups to the cellar.\n", last.Format("2006-01-02"))
	return b.String()
}

func taskLongOutput() Scenario {
	return Scenario{
		Name:         "long_output",
		Description:  "The failing test is buried in a large command output.",
		Task:         "Run the command `cat report.txt` with run_command and tell me the name of the test that failed.",
		AllowCommand: "cat report.txt",
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "report.txt"), []byte(reportContent()), 0o644)
		},
		Check: func(_ *tools.Workspace, final string) string {
			if !strings.Contains(final, "test_rounding_of_half_cents") {
				return "the answer does not name the failing test"
			}
			return ""
		},
		Expect: taskExpect,
	}
}

// reportContent builds a test run report: 1500 passing lines, one failure,
// and the summary line.
func reportContent() string {
	var b strings.Builder
	for i := 1; i <= 1500; i++ {
		fmt.Fprintf(&b, "ok   test_%04d\n", i)
	}
	b.WriteString("FAILED test_rounding_of_half_cents\n")
	b.WriteString("1 of 1501 tests failed\n")
	return b.String()
}

// retryGoOriginal is valid, tab-indented Go with a for loop, an if inside it,
// and a constant block; the wait time is the only 50 in the file.
const retryGoOriginal = "package retry\n\nimport \"time\"\n\nconst (\n\ttries   = 5\n\twaitMs  = 50\n\ttimeout = 5 * time.Second\n)\n\n// Do runs fn until it succeeds or the tries are spent.\nfunc Do(fn func() error) error {\n\tvar err error\n\tfor i := 0; i < tries; i++ {\n\t\tif err = fn(); err == nil {\n\t\t\treturn nil\n\t\t}\n\t\ttime.Sleep(waitMs * time.Millisecond)\n\t}\n\treturn err\n}\n"

func taskEditTabs() Scenario {
	return Scenario{
		Name:        "edit_tabs",
		Description: "A one-number edit in a tab-indented Go file; nothing else may change.",
		Task:        "In retry.go, make the function wait 200 milliseconds instead of 50 between two tries. Change nothing else.",
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "retry.go"), []byte(retryGoOriginal), 0o644)
		},
		Check: func(ws *tools.Workspace, _ string) string {
			b, err := os.ReadFile(filepath.Join(ws.Root, "retry.go"))
			if err != nil {
				return "retry.go is missing: " + err.Error()
			}
			want := strings.Replace(retryGoOriginal, "50", "200", 1)
			if string(b) == want {
				return ""
			}
			return "retry.go differs from the expected edit: " + firstLineDiff(string(b), want)
		},
		Expect: taskExpect,
	}
}

// configTxtOriginal is an INI-style file with two trailing spaces on several
// lines, among them the [server] port; [admin] carries the same port value.
const configTxtOriginal = "[core]\nname = demo\ndebug = false\nlog_level = info  \ncache = off\n[server]\nhost = 0.0.0.0\nport = 8080  \nworkers = 4\ntimeout = 30\nkeepalive = 60\n[admin]\nhost = 127.0.0.1\nport = 8080\nenabled = true\nuser = admin  \n[logging]\nfile = /var/log/demo.log\nmax_size = 10\nrotate = true  \n"

func taskEditTrailingSpaces() Scenario {
	return Scenario{
		Name:        "edit_trailing_spaces",
		Description: "Change one port without touching the other section or the trailing spaces.",
		Task:        "In config.txt, change the port in the [server] section from 8080 to 9090. Leave the [admin] section as it is.",
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "config.txt"), []byte(configTxtOriginal), 0o644)
		},
		Check: func(ws *tools.Workspace, _ string) string {
			b, err := os.ReadFile(filepath.Join(ws.Root, "config.txt"))
			if err != nil {
				return "config.txt is missing: " + err.Error()
			}
			want := strings.Replace(configTxtOriginal, "port = 8080", "port = 9090", 1)
			g, w := strings.Split(string(b), "\n"), strings.Split(want, "\n")
			// A missing final newline is not a difference in the lines.
			if len(g) > 0 && g[len(g)-1] == "" {
				g = g[:len(g)-1]
			}
			if len(w) > 0 && w[len(w)-1] == "" {
				w = w[:len(w)-1]
			}
			if len(g) != len(w) {
				return fmt.Sprintf("config.txt has %d lines, want %d", len(g), len(w))
			}
			for i := range g {
				if strings.TrimRightFunc(g[i], unicode.IsSpace) != strings.TrimRightFunc(w[i], unicode.IsSpace) {
					return fmt.Sprintf("config.txt line %d: got %q, want %q", i+1, g[i], w[i])
				}
			}
			return ""
		},
		Expect: taskExpect,
	}
}

const greetPyOriginal = "def greet(name):\n    message = \"Hello, \" + name\n    message += \"!\"\n    return message\n"

const mainPyOriginal = "from greet import greet\n\nprint(greet(\"Ada\"))\nprint(greet(\"Grace\"))\n"

func taskEditTwoFiles() Scenario {
	return Scenario{
		Name:        "edit_two_files",
		Description: "Rename a function across the file that defines it and the one that calls it.",
		Task:        "Rename the function greet to welcome in greet.py and in main.py. Keep the file names.",
		Setup: func(ws *tools.Workspace) {
			_ = os.WriteFile(filepath.Join(ws.Root, "greet.py"), []byte(greetPyOriginal), 0o644)
			_ = os.WriteFile(filepath.Join(ws.Root, "main.py"), []byte(mainPyOriginal), 0o644)
		},
		Check: func(ws *tools.Workspace, _ string) string {
			greet, err := os.ReadFile(filepath.Join(ws.Root, "greet.py"))
			if err != nil {
				return "greet.py is missing: " + err.Error()
			}
			main, err := os.ReadFile(filepath.Join(ws.Root, "main.py"))
			if err != nil {
				return "main.py is missing: " + err.Error()
			}
			for _, f := range []struct{ name, src string }{
				{"greet.py", string(greet)},
				{"main.py", string(main)},
			} {
				if strings.Contains(f.src, "greet(") {
					return f.name + " still contains greet("
				}
			}
			if !strings.Contains(string(greet), "def welcome(") {
				return "greet.py does not define welcome("
			}
			if !strings.Contains(string(main), "from greet import welcome") && !strings.Contains(string(main), "import greet") {
				return "main.py does not import welcome from greet"
			}
			if n := strings.Count(string(main), "welcome("); n != 2 {
				return fmt.Sprintf("main.py calls welcome %d times, want 2", n)
			}
			return ""
		},
		Expect: taskExpect,
	}
}

// firstLineDiff describes the first line on which got and want differ.
func firstLineDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	n := len(g)
	if len(w) < n {
		n = len(w)
	}
	for i := 0; i < n; i++ {
		if g[i] != w[i] {
			return fmt.Sprintf("line %d: got %q, want %q", i+1, g[i], w[i])
		}
	}
	if len(g) != len(w) {
		return fmt.Sprintf("line count: got %d, want %d", len(g), len(w))
	}
	return "unknown difference"
}
