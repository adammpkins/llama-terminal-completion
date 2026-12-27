package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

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
	if !strings.Contains(got, "1 task") || strings.Contains(got, "read_file") {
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
