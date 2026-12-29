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

// Summary holds aggregate pass/fail counts and total duration.
type Summary struct {
	Total    int
	Passed   int
	Failed   int
	Duration time.Duration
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

// WriteTo writes the report to the given writer.
func (r Report) WriteTo(w io.Writer) (int64, error) {
	n, err := fmt.Fprint(w, r.String())
	return int64(n), err
}

// AllPassed returns true if every scenario passed.
func (r Report) AllPassed() bool {
	return r.Summary.Failed == 0
}
