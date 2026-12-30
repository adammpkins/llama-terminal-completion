package tune

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// T is a fixed RFC3339 timestamp used by the test logs.
const T = "2026-12-29T10:00:00Z"

// line renders m as one audit-log line.
func line(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal log line: %v", err)
	}
	return string(b)
}

// analyze joins lines into a log and runs Analyze with no since filter.
func analyze(t *testing.T, lines ...string) []Finding {
	t.Helper()
	fs, err := Analyze(strings.NewReader(strings.Join(lines, "\n")), time.Time{})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return fs
}

type wantFinding struct {
	id      string
	count   int
	example string
	advice  string
}

// assertOnly asserts that fs holds exactly the one finding described by w.
func assertOnly(t *testing.T, fs []Finding, w wantFinding) {
	t.Helper()
	if len(fs) != 1 {
		t.Fatalf("expected exactly 1 finding, got %d: %+v", len(fs), fs)
	}
	got := fs[0]
	if got.ID != w.id || got.Count != w.count || got.Example != w.example || got.Advice != w.advice {
		t.Errorf("finding = %+v, want %+v", got, w)
	}
}

func TestAnalyzeThreshold(t *testing.T) {
	cases := []struct {
		name string
		gen  func(i int) map[string]any
		want wantFinding
	}{
		{
			name: "declined",
			gen: func(int) map[string]any {
				return map[string]any{"time": T, "tool": "write_file", "args": `{"path":"a.txt"}`, "decision": "declined"}
			},
			want: wantFinding{
				id:      "declined:write_file",
				count:   3,
				example: `{"path":"a.txt"}`,
				advice:  "The user often declines write_file; explain why it is needed before calling it, and prefer another way when there is one.",
			},
		},
		{
			name: "unknown-tool",
			gen: func(i int) map[string]any {
				names := []string{"zeta_tool", "alpha_tool", "mid_tool"}
				n := names[i%len(names)]
				return map[string]any{
					"time": T, "tool": n, "args": "{}", "decision": "unknown_tool",
					"error": `there is no tool "` + n + `"; the available tools are: exec, read_file`,
				}
			},
			want: wantFinding{
				id:      "unknown-tool",
				count:   3,
				example: `there is no tool "zeta_tool"; the available tools are: exec, read_file`,
				advice:  "Call only tools that are offered to you; invented tools seen in the log: alpha_tool, mid_tool, zeta_tool.",
			},
		},
		{
			name: "edit-not-unique",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "edit_file", "args": `{"path":"main.go"}`, "decision": "error",
					"error": "'old' text matches 2 times in main.go; include more surrounding context so it is unique",
				}
			},
			want: wantFinding{
				id:      "edit-not-unique",
				count:   3,
				example: "'old' text matches 2 times in main.go; include more surrounding context so it is unique",
				advice:  "Include more surrounding lines in edits so the old text matches exactly one place.",
			},
		},
		{
			name: "edit-not-found",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "edit_file", "args": `{"path":"main.go"}`, "decision": "error",
					"error": "'old' text not found in main.go",
				}
			},
			want: wantFinding{
				id:      "edit-not-found",
				count:   3,
				example: "'old' text not found in main.go",
				advice:  "Read the file again right before editing it, so the old text matches the current content.",
			},
		},
		{
			name: "bad-arguments",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "exec", "args": `{"command":"ls"}`, "decision": "error",
					"error": "invalid arguments: json: cannot unmarshal string into Go struct field .command",
				}
			},
			want: wantFinding{
				id:      "bad-arguments",
				count:   3,
				example: "invalid arguments: json: cannot unmarshal string into Go struct field .command",
				advice:  "Send valid JSON with every required field; check the tool's parameter schema before calling.",
			},
		},
		{
			name: "file-missing",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "read_file", "args": `{"path":"missing.txt"}`, "decision": "error",
					"error": "read missing.txt: open missing.txt: no such file or directory",
				}
			},
			want: wantFinding{
				id:      "file-missing",
				count:   3,
				example: "read missing.txt: open missing.txt: no such file or directory",
				advice:  "Check paths with list_dir or glob before reading a file.",
			},
		},
		{
			name: "loop",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "task_metrics", "decision": "error",
					"error": `loop_stopped: model repeated the same call exec("ls") 3 times within the last 10 calls`,
				}
			},
			want: wantFinding{
				id:      "loop",
				count:   3,
				example: `loop_stopped: model repeated the same call exec("ls") 3 times within the last 10 calls`,
				advice:  "Stop repeating a call that gave the same result; change the approach instead.",
			},
		},
		{
			name: "blocked",
			gen: func(int) map[string]any {
				return map[string]any{
					"time": T, "tool": "exec", "args": `{"command":"rm -rf ."}`, "decision": "blocked",
					"error": "This call was blocked by a rule the user set: no shell access",
				}
			},
			want: wantFinding{
				id:      "blocked",
				count:   3,
				example: "This call was blocked by a rule the user set: no shell access",
				advice:  "Do not retry what a rule blocks; say what was blocked.",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			two := make([]string, 2)
			for i := range two {
				two[i] = line(t, tc.gen(i))
			}
			if fs := analyze(t, two...); len(fs) != 0 {
				t.Errorf("2 occurrences: expected no findings, got %+v", fs)
			}
			three := make([]string, 3)
			for i := range three {
				three[i] = line(t, tc.gen(i))
			}
			assertOnly(t, analyze(t, three...), tc.want)
		})
	}
}

func TestAnalyzeSinceFilter(t *testing.T) {
	loop := func(ts string) string {
		return line(t, map[string]any{
			"time": ts, "tool": "task_metrics", "decision": "error",
			"error": "loop_stopped: iteration cap reached",
		})
	}
	logText := strings.Join([]string{
		loop("2026-12-29T09:00:00Z"), // before since: excluded
		loop("2026-12-29T10:00:00Z"), // at since: included
		loop("2026-12-29T11:00:00Z"), // after since: included
	}, "\n")
	since, err := time.Parse(time.RFC3339, "2026-12-29T10:00:00Z")
	if err != nil {
		t.Fatalf("parse since: %v", err)
	}

	fs, err := Analyze(strings.NewReader(logText), since)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(fs) != 0 {
		t.Errorf("with since: expected no findings (count 2 < 3), got %+v", fs)
	}

	fs, err = Analyze(strings.NewReader(logText), time.Time{})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	assertOnly(t, fs, wantFinding{
		id:      "loop",
		count:   3,
		example: "loop_stopped: iteration cap reached",
		advice:  "Stop repeating a call that gave the same result; change the approach instead.",
	})
}

func TestAnalyzeLongLine(t *testing.T) {
	big := line(t, map[string]any{
		"time": T, "tool": "write_file", "args": strings.Repeat("x", 2<<20),
		"decision": "declined", "error": strings.Repeat("y", 300), "model": "test-model",
	})
	small := line(t, map[string]any{"time": T, "tool": "write_file", "args": `{"path":"b.txt"}`, "decision": "declined"})
	assertOnly(t, analyze(t, big, small, small), wantFinding{
		id:      "declined:write_file",
		count:   3,
		example: strings.Repeat("y", 160),
		advice:  "The user often declines write_file; explain why it is needed before calling it, and prefer another way when there is one.",
	})
}

func TestAnalyzeSkipsBrokenLines(t *testing.T) {
	good := line(t, map[string]any{
		"time": T, "tool": "read_file", "args": `{"path":"x.txt"}`, "decision": "error",
		"error": "read x.txt: open x.txt: no such file or directory", "model": "test-model",
	})
	broken := []string{
		"",
		"   ",
		"this is not json",
		`{"time":`,
		`["not","an","object"]`,
		`{"time":"yesterday","tool":"read_file","decision":"error","error":"no such file"}`,
		`{"tool":"read_file","decision":"error","error":"no such file"}`,
		`{"time":"` + T + `","tool":"","decision":"error","error":"no such file"}`,
	}
	log := []string{good}
	log = append(log, broken[0:3]...)
	log = append(log, good)
	log = append(log, broken[3:6]...)
	log = append(log, good)
	log = append(log, broken[6:]...)
	assertOnly(t, analyze(t, log...), wantFinding{
		id:      "file-missing",
		count:   3,
		example: "read x.txt: open x.txt: no such file or directory",
		advice:  "Check paths with list_dir or glob before reading a file.",
	})
}

func TestAnalyzeSortOrder(t *testing.T) {
	mk := func(tool, decision, err string) string {
		return line(t, map[string]any{"time": T, "tool": tool, "decision": decision, "error": err})
	}
	var log []string
	for i := 0; i < 5; i++ {
		log = append(log, mk("task_metrics", "error", "loop_stopped: repetition spiral"))
	}
	for i := 0; i < 4; i++ {
		log = append(log, mk("read_file", "error", "read a.txt: open a.txt: no such file or directory"))
		log = append(log, mk("exec", "blocked", "This call was blocked by a rule the user set: no shell"))
	}
	fs := analyze(t, log...)
	if len(fs) != 3 {
		t.Fatalf("expected 3 findings, got %+v", fs)
	}
	wantIDs := []string{"loop", "blocked", "file-missing"} // count desc, then ID asc
	wantCounts := []int{5, 4, 4}
	for i, f := range fs {
		if f.ID != wantIDs[i] || f.Count != wantCounts[i] {
			t.Errorf("finding %d = (%s, %d), want (%s, %d)", i, f.ID, f.Count, wantIDs[i], wantCounts[i])
		}
	}
}

func TestAnalyzeRowCountsOnce(t *testing.T) {
	// Mentions both "matches" and "not found": must count for edit-not-unique only.
	r := line(t, map[string]any{
		"time": T, "tool": "edit_file", "decision": "error",
		"error": "'old' text matches 2 times in main.go; also not found in backup",
	})
	fs := analyze(t, r, r, r)
	assertOnly(t, fs, wantFinding{
		id:      "edit-not-unique",
		count:   3,
		example: "'old' text matches 2 times in main.go; also not found in backup",
		advice:  "Include more surrounding lines in edits so the old text matches exactly one place.",
	})
}

func TestAnalyzeErrorKeywords(t *testing.T) {
	t.Run("bad-arguments variants", func(t *testing.T) {
		rows := []map[string]any{
			{"time": T, "tool": "exec", "decision": "error", "error": "arguments do not match the tool schema: missing property command"},
			{"time": T, "tool": "exec", "decision": "error", "error": "arguments do not match the tool schema: wrong type"},
			{"time": T, "tool": "exec", "decision": "error", "error": "malformed tool call arguments"},
		}
		var log []string
		for _, m := range rows {
			log = append(log, line(t, m))
		}
		assertOnly(t, analyze(t, log...), wantFinding{
			id:      "bad-arguments",
			count:   3,
			example: "arguments do not match the tool schema: missing property command",
			advice:  "Send valid JSON with every required field; check the tool's parameter schema before calling.",
		})
	})
	t.Run("file-missing variants", func(t *testing.T) {
		rows := []map[string]any{
			{"time": T, "tool": "list_dir", "decision": "error", "error": "list c:\\nope: The system cannot find the file specified."},
			{"time": T, "tool": "read_file", "decision": "error", "error": "read a.txt: open a.txt: no such file or directory"},
			{"time": T, "tool": "read_file", "decision": "error", "error": "read b.txt: the file does not exist"},
		}
		var log []string
		for _, m := range rows {
			log = append(log, line(t, m))
		}
		assertOnly(t, analyze(t, log...), wantFinding{
			id:      "file-missing",
			count:   3,
			example: "list c:\\nope: The system cannot find the file specified.",
			advice:  "Check paths with list_dir or glob before reading a file.",
		})
	})
}

func TestAnalyzeUnknownToolNamesCapped(t *testing.T) {
	names := []string{"delta_tool", "echo_tool", "bravo_tool", "charlie_tool", "alpha_tool"}
	var log []string
	for _, n := range names {
		log = append(log, line(t, map[string]any{
			"time": T, "tool": n, "decision": "unknown_tool",
			"error": `there is no tool "` + n + `"; the available tools are: exec`,
		}))
	}
	assertOnly(t, analyze(t, log...), wantFinding{
		id:      "unknown-tool",
		count:   5,
		example: `there is no tool "delta_tool"; the available tools are: exec`,
		advice:  "Call only tools that are offered to you; invented tools seen in the log: alpha_tool, bravo_tool, charlie_tool (and 2 more).",
	})
}

func TestAnalyzeIgnoresUncountedRows(t *testing.T) {
	log := []string{
		line(t, map[string]any{"time": T, "tool": "exec", "args": `{"command":"ls"}`, "decision": "executed"}),
		line(t, map[string]any{"time": T, "tool": "task_metrics", "decision": "error", "error": "retries_exhausted: fallback produced"}),
		line(t, map[string]any{"time": T, "tool": "exec", "decision": "error", "error": "exit status 1"}),
		line(t, map[string]any{"time": T, "tool": "exec", "decision": "error", "error": "The system cannot find the file specified."}),
	}
	if fs := analyze(t, log...); len(fs) != 0 {
		t.Errorf("expected no findings, got %+v", fs)
	}
}

func TestProposeAppendsSection(t *testing.T) {
	fs := []Finding{
		{ID: "edit-not-unique", Count: 5, Example: "e", Advice: "Include more surrounding lines in edits so the old text matches exactly one place."},
		{ID: "loop", Count: 3, Example: "l", Advice: "Stop repeating a call that gave the same result; change the approach instead."},
	}
	sys := "You are a careful engineer."
	want := sys + "\n\n# Learned from your own runs\n" +
		"- Include more surrounding lines in edits so the old text matches exactly one place.\n" +
		"- Stop repeating a call that gave the same result; change the approach instead."
	got, added := Propose(sys, fs)
	if got != want {
		t.Errorf("Propose = %q, want %q", got, want)
	}
	if len(added) != 2 || added[0].ID != "edit-not-unique" || added[1].ID != "loop" {
		t.Errorf("added = %+v, want the two input findings in order", added)
	}
}

func TestProposeTwiceSameText(t *testing.T) {
	fs := []Finding{
		{ID: "blocked", Count: 3, Advice: "Do not retry what a rule blocks; say what was blocked."},
		{ID: "file-missing", Count: 4, Advice: "Check paths with list_dir or glob before reading a file."},
		{ID: "loop", Count: 7, Advice: "Stop repeating a call that gave the same result; change the approach instead."},
	}
	sys := "Base prompt.\n" // trailing newline exercises the trim
	p1, _ := Propose(sys, fs)
	p2, _ := Propose(p1, fs)
	if p1 != p2 {
		t.Errorf("second Propose changed the text:\nfirst:  %q\nsecond: %q", p1, p2)
	}
	if n := strings.Count(p1, "# Learned from your own runs"); n != 1 {
		t.Errorf("marker appears %d times, want 1", n)
	}
	want := "Base prompt.\n\n# Learned from your own runs\n" +
		"- Do not retry what a rule blocks; say what was blocked.\n" +
		"- Check paths with list_dir or glob before reading a file.\n" +
		"- Stop repeating a call that gave the same result; change the approach instead."
	if p1 != want {
		t.Errorf("Propose = %q, want %q", p1, want)
	}
}

func TestProposeReplacesExistingSection(t *testing.T) {
	stale := "Base prompt.\n\n# Learned from your own runs\n- old advice one\n- old advice two"
	fs := []Finding{{ID: "loop", Count: 3, Advice: "new advice"}}
	want := "Base prompt.\n\n# Learned from your own runs\n- new advice"
	got, _ := Propose(stale, fs)
	if got != want {
		t.Errorf("Propose = %q, want %q", got, want)
	}
}

func TestProposeNoFindings(t *testing.T) {
	t.Run("no section: unchanged", func(t *testing.T) {
		sys := "Base prompt.\n"
		got, added := Propose(sys, nil)
		if got != sys {
			t.Errorf("Propose = %q, want unchanged %q", got, sys)
		}
		if added != nil {
			t.Errorf("added = %+v, want nil", added)
		}
	})
	t.Run("section present: removed", func(t *testing.T) {
		stale := "Base prompt.\n\n# Learned from your own runs\n- old advice"
		got, added := Propose(stale, nil)
		if got != "Base prompt." {
			t.Errorf("Propose = %q, want %q", got, "Base prompt.")
		}
		if added != nil {
			t.Errorf("added = %+v, want nil", added)
		}
	})
}

func TestClipRuneBoundary(t *testing.T) {
	if got := clip("€"); got != "€" {
		t.Errorf("clip short = %q", got)
	}
	s := strings.Repeat("€", 60) // 180 bytes
	got := clip(s)
	if len(got) != 159 {
		t.Errorf("clip len = %d, want 159 (rune boundary)", len(got))
	}
	if !strings.HasSuffix(got, "€") {
		t.Errorf("clip split a rune: %q", got[len(got)-4:])
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine("a\tb\nc\r\nd"); got != "a b c d" {
		t.Errorf("oneLine = %q, want %q", got, "a b c d")
	}
}

func TestAnalyzeStepLimitIsNotALoop(t *testing.T) {
	line := `{"time":"2026-12-29T10:00:00Z","tool":"task_metrics","decision":"error","error":"loop_stopped: agent stopped after reaching max iterations (25)"}` + "\n"
	got, err := Analyze(strings.NewReader(strings.Repeat(line, 3)), time.Time{})
	if err != nil || len(got) != 1 || got[0].ID != "too-many-steps" || !strings.Contains(got[0].Advice, "several independent tool calls") {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestAnalyzeCallWrittenAsText(t *testing.T) {
	row := line(t, map[string]any{"time": T, "tool": "read_file", "decision": "text_call"})
	fs := analyze(t, row, row, row, row, row)
	if len(fs) != 1 || fs[0].ID != "text-call" || !strings.Contains(fs[0].Advice, "never write them as text") {
		t.Errorf("findings: %+v", fs)
	}
}

func TestAnalyzeEditErrorIgnoresQuotedFileLines(t *testing.T) {
	row := line(t, map[string]any{"time": T, "tool": "edit_file", "decision": "error",
		"error": "'old' text not found in a.go; the closest lines are:\nif matches > 1 { // must be unique"})
	fs := analyze(t, row, row, row, row, row)
	if len(fs) != 1 || fs[0].ID != "edit-not-found" {
		t.Errorf("findings: %+v", fs)
	}
}
