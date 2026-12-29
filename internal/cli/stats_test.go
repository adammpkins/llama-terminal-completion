package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const statsLog = `{"time":"2026-12-01T10:00:00Z","tool":"read_file","args":"{}","decision":"executed"}
{"time":"2026-12-01T10:00:01Z","tool":"task_metrics","args":"","decision":"executed","usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110},"duration_ms":1000}
not json
{"time":"2026-12-20T10:00:00Z","tool":"read_file","args":"{}","decision":"executed"}
{"time":"2026-12-20T10:00:00Z","tool":"read_file","args":"{}","decision":"error","error":"missing"}
{"time":"2026-12-20T10:00:00Z","tool":"write_file","args":"{}","decision":"declined"}
{"time":"2026-12-20T10:00:00Z","tool":"run_command","args":"{}","decision":"blocked","agent":"subagent"}
{"time":"2026-12-20T10:00:09Z","tool":"task_metrics","args":"","decision":"error","usage":{"prompt_tokens":1000,"completion_tokens":234,"total_tokens":1234},"duration_ms":2500}
{"time":"2026-12-20T11:00:00Z","tool":"task_metrics","args":"","decision":"executed","usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0},"duration_ms":500}
{"time":"2026-12-20T12:00:00Z","tool":"task_met`

func TestReadStats(t *testing.T) {
	s, err := readStats(strings.NewReader(statsLog), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tasks != 3 || s.FailedTasks != 1 || s.TasksWithoutUsage != 1 || s.PromptTokens != 1100 || s.CompletionTokens != 244 || s.TotalTokens != 1344 || s.DurationMs != 4000 {
		t.Errorf("totals = %+v", s)
	}
	if s.SkippedLines != 2 {
		t.Errorf("skipped = %d, want the broken line and the cut-off one", s.SkippedLines)
	}
	want := []toolStats{
		{Tool: "read_file", Calls: 3, Failed: 1},
		{Tool: "run_command", Calls: 1, Blocked: 1},
		{Tool: "write_file", Calls: 1, Declined: 1},
	}
	if len(s.Tools) != len(want) {
		t.Fatalf("tools = %+v", s.Tools)
	}
	for i := range want {
		if s.Tools[i] != want[i] {
			t.Errorf("tool %d = %+v, want %+v (most calls first, then by name)", i, s.Tools[i], want[i])
		}
	}

	since, _ := time.Parse(time.RFC3339, "2026-12-15T00:00:00Z")
	if s, _ = readStats(strings.NewReader(statsLog), since); s.Tasks != 2 || s.TotalTokens != 1234 {
		t.Errorf("since: %+v", s)
	}
}

func TestReadStatsSurvivesHugeLines(t *testing.T) {
	log := `{"time":"2026-12-20T10:00:00Z","tool":"write_file","args":"` + strings.Repeat("x", 3<<20) + `","decision":"executed"}` + "\n" + statsLog
	s, err := readStats(strings.NewReader(log), time.Time{})
	if err != nil || s.Tasks != 3 {
		t.Errorf("tasks %d, err %v", s.Tasks, err)
	}
}

func TestRenderStats(t *testing.T) {
	s, _ := readStats(strings.NewReader(statsLog), time.Time{})
	var b bytes.Buffer
	renderStats(&b, s)
	for _, want := range []string{"1,344", "1,100", "244", "read_file", "3 tasks", "1 failed", "1 without token counts"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
	b.Reset()
	renderStats(&b, usageStats{})
	if !strings.Contains(b.String(), "No agent runs") {
		t.Errorf("empty log: %q", b.String())
	}
	data, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(data), `"total_tokens":1344`) || !strings.Contains(string(data), `"failed_tasks":1`) {
		t.Errorf("json = %s, %v", data, err)
	}
}

func TestReadStatsCountsAPinnedSubagentForItsModel(t *testing.T) {
	log := `{"time":"2026-12-29T10:00:00Z","tool":"subagent_metrics","model":"small","decision":"executed","duration_ms":10,"usage":{"prompt_tokens":4,"completion_tokens":1,"total_tokens":5}}
{"time":"2026-12-29T10:00:01Z","tool":"task_metrics","model":"big","decision":"executed","duration_ms":20,"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}
`
	s, err := readStats(strings.NewReader(log), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tasks != 1 || s.TotalTokens != 15 || s.DurationMs != 30 || len(s.Tools) != 0 {
		t.Errorf("totals = %+v", s)
	}
	if len(s.Models) != 2 || s.Models[0].Model != "big" || s.Models[0].TotalTokens != 10 || s.Models[1].TotalTokens != 5 || s.Models[1].Tasks != 0 {
		t.Errorf("models = %+v", s.Models)
	}
}
