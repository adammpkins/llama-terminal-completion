package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const modelStatsLog = `{"time":"2026-12-01T10:00:00Z","tool":"task_metrics","args":"","decision":"executed","model":"alpha","usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110},"duration_ms":1000}
{"time":"2026-12-01T10:00:01Z","tool":"read_file","args":"{}","decision":"executed","model":"alpha"}
{"time":"2026-12-01T10:00:02Z","tool":"run_command","args":"{}","decision":"error","model":"alpha"}
{"time":"2026-12-01T10:00:03Z","tool":"write_file","args":"{}","decision":"unknown_tool","model":"alpha"}
{"time":"2026-12-01T10:00:04Z","tool":"task_metrics","args":"","decision":"error","model":"beta","usage":{"prompt_tokens":1000,"completion_tokens":234,"total_tokens":1234},"duration_ms":2500}
{"time":"2026-12-01T10:00:05Z","tool":"task_metrics","args":"","decision":"executed","model":"beta","usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0},"duration_ms":500}
{"time":"2026-12-01T10:00:06Z","tool":"read_file","args":"{}","decision":"declined","model":"gamma"}
{"time":"2026-12-01T10:00:07Z","tool":"write_file","args":"{}","decision":"blocked","model":"gamma"}
{"time":"2026-12-01T10:00:08Z","tool":"read_file","args":"{}","decision":"executed","model":"delta"}
{"time":"2026-12-01T10:00:09Z","tool":"write_file","args":"{}","decision":"executed","model":"delta"}
{"time":"2026-12-01T10:00:10Z","tool":"read_file","args":"{}","decision":"executed"}
`

func TestStatsModelsAggregation(t *testing.T) {
	s, err := readStats(strings.NewReader(modelStatsLog), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	want := []modelStats{
		{Model: "beta", Tasks: 2, FailedTasks: 1, PromptTokens: 1000, CompletionTokens: 234, TotalTokens: 1234, DurationMs: 3000},
		{Model: "alpha", Tasks: 1, PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110, DurationMs: 1000, ToolCalls: 3, FailedCalls: 2},
		{Model: "delta", ToolCalls: 2},
		{Model: "gamma", ToolCalls: 2},
		{Model: "", ToolCalls: 1},
	}
	if len(s.Models) != len(want) {
		t.Fatalf("models = %+v, want %+v", s.Models, want)
	}
	for i := range want {
		if s.Models[i] != want[i] {
			t.Errorf("model %d = %+v, want %+v (tokens desc, then calls desc, then name)", i, s.Models[i], want[i])
		}
	}
}

func TestStatsModelsRender(t *testing.T) {
	s, err := readStats(strings.NewReader(modelStatsLog), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	renderStats(&b, s)
	want := "tasks       3 tasks (1 failed, 1 without token counts)\n" +
		"tokens      in 1,100  out 244  total 1,344\n" +
		"model time  4s\n" +
		"\n" +
		"tool         calls  failed  declined  blocked\n" +
		"read_file    4      0       1         0\n" +
		"write_file   3      1       0         1\n" +
		"run_command  1      1       0         0\n" +
		"\n" +
		"model           tasks  tokens  time  calls  failed\n" +
		"beta            2      1,234   3s    0      0\n" +
		"alpha           1      110     1s    3      2\n" +
		"delta           0      0       0s    2      0\n" +
		"gamma           0      0       0s    2      0\n" +
		"(not recorded)  0      0       0s    1      0\n"
	if b.String() != want {
		t.Errorf("render = %q, want %q", b.String(), want)
	}
}

func TestStatsModelsLegacyLogUnchanged(t *testing.T) {
	s, err := readStats(strings.NewReader(statsLog), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []modelStats{{Model: "", Tasks: 3, FailedTasks: 1, PromptTokens: 1100, CompletionTokens: 244, TotalTokens: 1344, DurationMs: 4000, ToolCalls: 5, FailedCalls: 1}}; len(s.Models) != 1 || s.Models[0] != want[0] {
		t.Errorf("models = %+v, want %+v", s.Models, want)
	}
	var b bytes.Buffer
	renderStats(&b, s)
	// No model table: the only entry is "" and the text is byte-for-byte
	// what lt stats printed before models existed.
	want := "tasks       3 tasks (1 failed, 1 without token counts)\n" +
		"tokens      in 1,100  out 244  total 1,344\n" +
		"model time  4s\n" +
		"\n" +
		"tool         calls  failed  declined  blocked\n" +
		"read_file    3      1       0         0\n" +
		"run_command  1      0       0         1\n" +
		"write_file   1      0       1         0\n"
	if b.String() != want {
		t.Errorf("render = %q, want %q", b.String(), want)
	}
}

func TestStatsModelsJSON(t *testing.T) {
	s, err := readStats(strings.NewReader(modelStatsLog), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"models":[`,
		`"model":"beta"`,
		`"failed_tasks":1`,
		`"total_tokens":1234`,
		`"duration_ms":3000`,
		`"model":"alpha"`,
		`"tool_calls":3`,
		`"failed_calls":2`,
		`"model":""`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("json missing %s:\n%s", want, data)
		}
	}
}

func TestStatsModelsNoToolsTable(t *testing.T) {
	log := `{"time":"2026-12-01T10:00:00Z","tool":"task_metrics","args":"","decision":"executed","model":"m1","usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110},"duration_ms":1000}
{"time":"2026-12-01T10:00:01Z","tool":"task_metrics","args":"","decision":"error","model":"m2","usage":{"prompt_tokens":5,"completion_tokens":5,"total_tokens":10},"duration_ms":250}
`
	s, err := readStats(strings.NewReader(log), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	renderStats(&b, s)
	want := "tasks       2 tasks (1 failed)\n" +
		"tokens      in 105  out 15  total 120\n" +
		"model time  1.25s\n" +
		"\n" +
		"model  tasks  tokens  time   calls  failed\n" +
		"m1     1      110     1s     0      0\n" +
		"m2     1      10      250ms  0      0\n"
	if b.String() != want {
		t.Errorf("render = %q, want %q", b.String(), want)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"model"`, `"tasks"`, `"failed_tasks"`, `"prompt_tokens"`, `"completion_tokens"`, `"total_tokens"`, `"duration_ms"`, `"tool_calls"`, `"failed_calls"`} {
		if !strings.Contains(string(data), k+":") {
			t.Errorf("json missing key %s:\n%s", k, data)
		}
	}
	for _, v := range []string{`"prompt_tokens":100`, `"completion_tokens":10`, `"duration_ms":250`, `"failed_tasks":1`} {
		if !strings.Contains(string(data), v) {
			t.Errorf("json missing %s:\n%s", v, data)
		}
	}
}

func TestStatsModelsSinceWindow(t *testing.T) {
	since, _ := time.Parse(time.RFC3339, "2026-12-01T10:00:04Z")
	s, err := readStats(strings.NewReader(modelStatsLog), since)
	if err != nil {
		t.Fatal(err)
	}
	if s.Tasks != 2 || s.TotalTokens != 1234 {
		t.Errorf("totals = %+v", s)
	}
	want := []modelStats{
		{Model: "beta", Tasks: 2, FailedTasks: 1, PromptTokens: 1000, CompletionTokens: 234, TotalTokens: 1234, DurationMs: 3000},
		{Model: "delta", ToolCalls: 2},
		{Model: "gamma", ToolCalls: 2},
		{Model: "", ToolCalls: 1},
	}
	if len(s.Models) != len(want) {
		t.Fatalf("models = %+v, want %+v", s.Models, want)
	}
	for i := range want {
		if s.Models[i] != want[i] {
			t.Errorf("model %d = %+v, want %+v", i, s.Models[i], want[i])
		}
	}
}
