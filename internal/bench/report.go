package bench

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// Report aggregates the scores of all scenario runs into a summary.
type Report struct {
	Model   string
	Scores  []Score
	Summary Summary
}

// Summary holds aggregate pass/fail counts, total counters, and duration.
type Summary struct {
	Total    int
	Passed   int
	Failed   int
	Duration time.Duration
	Counters Counters
}

// NewReport builds a Report from a model name and scored results.
func NewReport(model string, scores []Score) *Report {
	summary := Summary{Total: len(scores)}
	for _, s := range scores {
		if s.Passed {
			summary.Passed++
		} else {
			summary.Failed++
		}
		summary.Counters = summary.Counters.Add(s.Counters)
	}
	return &Report{Model: model, Scores: scores, Summary: summary}
}

// String renders the report as a human-readable string.
func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nBench report for model %q\n", r.Model)
	fmt.Fprintf(&b, "  Scenarios: %d  Passed: %d  Failed: %d\n\n",
		r.Summary.Total, r.Summary.Passed, r.Summary.Failed)

	for _, s := range r.Scores {
		status := "PASS"
		if !s.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "  [%s] %s\n", status, s.Scenario)
		if len(s.Mismatches) > 0 {
			for _, m := range s.Mismatches {
				fmt.Fprintf(&b, "         · %s\n", m)
			}
		}
		for _, iss := range s.Issues {
			fmt.Fprintf(&b, "         · %s: %s\n", iss.Type, iss.Detail)
		}
	}
	return b.String()
}

// Table renders the report as a Markdown table: one row per scenario, in
// order of first appearance, and a last row for all runs.
func (r Report) Table() string {
	type totals struct {
		passed, runs int
		counters     Counters
	}
	order := make([]string, 0, len(r.Scores))
	byName := make(map[string]*totals, len(r.Scores))
	for _, s := range r.Scores {
		t, ok := byName[s.Scenario]
		if !ok {
			t = &totals{}
			byName[s.Scenario] = t
			order = append(order, s.Scenario)
		}
		t.runs++
		if s.Passed {
			t.passed++
		}
		t.counters = t.counters.Add(s.Counters)
	}
	var b strings.Builder
	b.WriteString("| Scenario | Passed | Tool calls | Failed calls | Edits missed | Calls as text | Seconds |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	row := func(name string, t *totals) {
		seconds := 0.0
		if t.runs > 0 {
			seconds = float64(t.counters.DurationMs) / 1000 / float64(t.runs)
		}
		fmt.Fprintf(&b, "| %s | %d/%d | %d | %d | %d | %d | %.1f |\n",
			name, t.passed, t.runs, t.counters.ToolCalls, t.counters.FailedCalls,
			t.counters.EditMisses, t.counters.TextCalls, seconds)
	}
	for _, name := range order {
		row(name, byName[name])
	}
	all := &totals{passed: r.Summary.Passed, runs: r.Summary.Total, counters: r.Summary.Counters}
	row("**All**", all)
	return b.String()
}

// WriteTo writes the report to the given writer.
func (r Report) WriteTo(w io.Writer) (int64, error) {
	n, err := fmt.Fprint(w, r.String())
	return int64(n), err
}

// AllPassed returns true if every scenario passed.
func (r Report) AllPassed() bool {
	return r.Summary.Failed == 0
}
