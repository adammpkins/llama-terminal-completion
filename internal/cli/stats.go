// Package cli: lt stats reports what agent runs cost in tokens and time.
//
// The data comes from the agent audit log (one JSON object per line, see
// auditLogger in agent.go). A row with tool "task_metrics" closes one task
// and carries its usage and duration; every other row is one tool call.
package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// usageStats aggregates the audit log over a time window.
type usageStats struct {
	Tasks             int         `json:"tasks"`
	FailedTasks       int         `json:"failed_tasks"`
	TasksWithoutUsage int         `json:"tasks_without_usage"`
	PromptTokens      int64       `json:"prompt_tokens"`
	CompletionTokens  int64       `json:"completion_tokens"`
	TotalTokens       int64       `json:"total_tokens"`
	DurationMs        int64       `json:"duration_ms"`
	SkippedLines      int         `json:"skipped_lines"`
	Tools             []toolStats `json:"tools"`
}

// toolStats holds the per-tool call counts.
type toolStats struct {
	Tool     string `json:"tool"`
	Calls    int    `json:"calls"`
	Failed   int    `json:"failed"`
	Declined int    `json:"declined"`
	Blocked  int    `json:"blocked"`
}

// statsRow is the subset of an audit-log line that stats care about.
// Deliberately not agent.AuditEntry so the CLI does not depend on the
// agent package's internal shape beyond the on-disk contract.
type statsRow struct {
	Time       string `json:"time"`
	Tool       string `json:"tool"`
	Decision   string `json:"decision"`
	DurationMs int64  `json:"duration_ms"`
	Usage      struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
}

// readStats reads the audit log from r and aggregates it. A zero since
// means everything; rows older than since are left out. Broken lines are
// skipped and counted in SkippedLines, blank lines ignored. Lines may be
// arbitrarily long (megabytes of args), so the reader must not impose a
// scanner-style limit.
func readStats(r io.Reader, since time.Time) (usageStats, error) {
	var s usageStats
	if r == nil {
		return s, nil
	}
	br := bufio.NewReaderSize(r, 1<<16)
	idx := make(map[string]int)
	for {
		line, rerr := br.ReadString('\n')
		if strings.TrimSpace(line) != "" {
			processAuditLine(&s, idx, line, since)
		}
		if rerr != nil {
			if rerr != io.EOF {
				return s, rerr
			}
			break
		}
	}
	// Most-called tools first; name breaks ties so output is stable.
	sort.Slice(s.Tools, func(i, j int) bool {
		if s.Tools[i].Calls != s.Tools[j].Calls {
			return s.Tools[i].Calls > s.Tools[j].Calls
		}
		return s.Tools[i].Tool < s.Tools[j].Tool
	})
	return s, nil
}

// processAuditLine folds one raw line into s. Skips broken lines and rows
// outside the window; updates the tool table via idx (tool name -> slot in
// s.Tools) so the table stays allocation-light.
func processAuditLine(s *usageStats, idx map[string]int, line string, since time.Time) {
	var row statsRow
	if err := json.Unmarshal([]byte(line), &row); err != nil {
		s.SkippedLines++
		return
	}
	t, err := time.Parse(time.RFC3339, row.Time)
	if err != nil && !since.IsZero() {
		// Without a usable timestamp we cannot place the row relative to
		// the window, so treat it as broken.
		s.SkippedLines++
		return
	}
	if !since.IsZero() && t.Before(since) {
		return
	}
	if row.Tool == "task_metrics" {
		s.Tasks++
		if row.Decision == "error" {
			s.FailedTasks++
		}
		s.PromptTokens += row.Usage.PromptTokens
		s.CompletionTokens += row.Usage.CompletionTokens
		s.TotalTokens += row.Usage.TotalTokens
		if row.Usage.TotalTokens == 0 {
			s.TasksWithoutUsage++
		}
		s.DurationMs += row.DurationMs
		return
	}
	i, ok := idx[row.Tool]
	if !ok {
		i = len(s.Tools)
		idx[row.Tool] = i
		s.Tools = append(s.Tools, toolStats{Tool: row.Tool})
	}
	s.Tools[i].Calls++
	switch row.Decision {
	case "error", "unknown_tool":
		s.Tools[i].Failed++
	case "declined":
		s.Tools[i].Declined++
	case "blocked":
		s.Tools[i].Blocked++
	}
}

// renderStats writes a short, aligned plain-text report to w. There is no
// cost line on purpose: local models have no price.
func renderStats(w io.Writer, s usageStats) {
	if s.Tasks == 0 && len(s.Tools) == 0 {
		fmt.Fprintln(w, "No agent runs recorded yet.")
		fmt.Fprintln(w, "Run `lt agent` to start.")
		return
	}
	tasks := fmt.Sprintf("%d tasks", s.Tasks)
	var notes []string
	if s.FailedTasks > 0 {
		notes = append(notes, fmt.Sprintf("%d failed", s.FailedTasks))
	}
	if s.TasksWithoutUsage > 0 {
		notes = append(notes, fmt.Sprintf("%d without token counts", s.TasksWithoutUsage))
	}
	if len(notes) > 0 {
		tasks += " (" + strings.Join(notes, ", ") + ")"
	}
	fmt.Fprintf(w, "tasks       %s\n", tasks)
	fmt.Fprintf(w, "tokens      in %s  out %s  total %s\n", formatThousands(s.PromptTokens), formatThousands(s.CompletionTokens), formatThousands(s.TotalTokens))
	fmt.Fprintf(w, "model time  %s\n", time.Duration(s.DurationMs)*time.Millisecond)
	fmt.Fprintln(w)

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "tool\tcalls\tfailed\tdeclined\tblocked")
	for _, t := range s.Tools {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\n", t.Tool, t.Calls, t.Failed, t.Declined, t.Blocked)
	}
	_ = tw.Flush()
}

// formatThousands renders n with thousands separators (1234 -> "1,234").
func formatThousands(n int64) string {
	if n < 0 {
		return "-" + formatThousands(-n)
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// lt stats command
// ---------------------------------------------------------------------------

var (
	statsDays int
	statsJSON bool
)

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show what your agent runs cost in tokens and time",
	Long: `Show what your agent runs have cost: tasks completed, tokens used,
model time, and per-tool call counts, read from the local audit log.
Local models have no price, so costs are reported in tokens and time.

Nothing leaves your machine; the log lives in your OS config directory.

Examples:
  lt stats             # All recorded agent activity
  lt stats --days 7    # Activity from the last 7 days
  lt stats --json      # Machine-readable JSON output`,
	RunE: runStats,
}

func init() {
	statsCmd.Flags().IntVar(&statsDays, "days", 0, "Only count activity from the last N days (0 = everything)")
	statsCmd.Flags().BoolVar(&statsJSON, "json", false, "Output raw JSON instead of text")
	rootCmd.AddCommand(statsCmd)
}

// runStats reads the audit log and renders the report (or JSON) to stdout.
// A missing log is not an error: it just means nothing was recorded yet.
func runStats(cmd *cobra.Command, _ []string) error {
	if statsDays < 0 {
		return fmt.Errorf("--days must be 0 or a positive number")
	}
	since := time.Time{}
	if statsDays > 0 {
		since = time.Now().Add(-time.Duration(statsDays) * 24 * time.Hour)
	}

	f, err := os.Open(auditLogPath())
	if err != nil {
		if os.IsNotExist(err) {
			f = nil
		} else {
			return fmt.Errorf("open audit log: %w", err)
		}
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	s, err := readStats(f, since)
	if err != nil {
		return fmt.Errorf("read audit log: %w", err)
	}

	out := cmd.OutOrStdout()
	if statsJSON {
		data, merr := json.MarshalIndent(s, "", "  ")
		if merr != nil {
			return merr
		}
		fmt.Fprintln(out, string(data))
		return nil
	}
	renderStats(out, s)
	return nil
}

func TestStatsCommandEdgeCases(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)

	oldDays, oldJSON := statsDays, statsJSON
	defer func() { statsDays, statsJSON = oldDays, oldJSON }()

	run := func() (string, error) {
		var b strings.Builder
		c := &cobra.Command{}
		c.SetOut(&b)
		err := runStats(c, nil)
		return b.String(), err
	}

	// A missing log is not an error.
	statsDays, statsJSON = 0, false
	got, err := run()
	if err != nil {
		t.Fatalf("missing log: %v", err)
	}
	if !strings.Contains(got, "No agent runs recorded yet.") || !strings.Contains(got, "lt agent") {
		t.Errorf("missing log output: %q", got)
	}

	// Negative --days is an error.
	statsDays = -1
	if _, err := run(); err == nil {
		t.Error("negative days: expected error, got nil")
	}

	// One old row (24h ago) and one recent row (2h ago).
	now := time.Now()
	path := auditLogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	log := fmt.Sprintf(
		"{\"time\":%q,\"tool\":\"read_file\",\"args\":\"{}\",\"decision\":\"executed\"}\n"+
			"{\"time\":%q,\"tool\":\"task_metrics\",\"args\":\"\",\"decision\":\"executed\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1,\"total_tokens\":6},\"duration_ms\":10}\n",
		now.Add(-24*time.Hour).UTC().Format(time.RFC3339),
		now.Add(-2*time.Hour).UTC().Format(time.RFC3339))
	if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}

	// --days 1 keeps only the recent row.
	statsDays, statsJSON = 1, false
	got, err = run()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "1 tasks") || strings.Contains(got, "read_file") {
		t.Errorf("--days 1 should exclude the older row: %q", got)
	}

	// --days 0 --json emits the full aggregate as JSON.
	statsDays, statsJSON = 0, true
	got, err = run()
	if err != nil {
		t.Fatal(err)
	}
	var s usageStats
	if err := json.Unmarshal([]byte(got), &s); err != nil {
		t.Fatalf("json output: %v\n%s", err, got)
	}
	if s.Tasks != 1 || s.TotalTokens != 6 || len(s.Tools) != 1 || s.Tools[0].Tool != "read_file" || s.Tools[0].Calls != 1 {
		t.Errorf("json stats = %+v", s)
	}

	// An empty log file is not an error.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	statsDays, statsJSON = 0, false
	got, err = run()
	if err != nil || !strings.Contains(got, "No agent runs recorded yet.") {
		t.Errorf("empty log: %q, %v", got, err)
	}
}
