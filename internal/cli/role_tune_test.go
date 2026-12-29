package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/roles"
)

// tuneTestNow pins the clock of the tune tests; audit rows are written
// relative to it.
var tuneTestNow = time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

const (
	sqlRoleYAML = `name: sql
system: |
  You are a SQL expert.
  Answer with SQL only.
model: fast-model
temperature: 0.2
tools:
  - read_file
`
	sqlBaseSystem  = "You are a SQL expert.\nAnswer with SQL only.\n"
	sqlTunedSystem = sqlBaseSystem +
		"\n# Learned from your own runs\n" +
		"- Do not retry what a rule blocks; say what was blocked.\n" +
		"- Read the file again right before editing it, so the old text matches the current content."
)

// tuneOpts selects the flags and inputs of one tune run.
type tuneOpts struct {
	days int
	yes  bool
	undo bool
	role string
	in   io.Reader
	now  time.Time
}

// tuneRun runs "lt role tune" with the given flags and arguments and returns
// both outputs. It pins the clock to opts.now (or tuneTestNow) and resets
// every flag it touches.
func tuneRun(t *testing.T, opts tuneOpts, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	oldDays, oldYes, oldUndo, oldRole := tuneDays, tuneYes, tuneUndo, roleName
	tuneDays, tuneYes, tuneUndo, roleName = opts.days, opts.yes, opts.undo, opts.role
	t.Cleanup(func() { tuneDays, tuneYes, tuneUndo, roleName = oldDays, oldYes, oldUndo, oldRole })
	when := opts.now
	if when.IsZero() {
		when = tuneTestNow
	}
	oldNow := nowFunc
	nowFunc = func() time.Time { return when }
	t.Cleanup(func() { nowFunc = oldNow })
	var out, errBuf bytes.Buffer
	roleTuneCmd.SetOut(&out)
	roleTuneCmd.SetErr(&errBuf)
	if opts.in != nil {
		roleTuneCmd.SetIn(opts.in)
	}
	t.Cleanup(func() {
		roleTuneCmd.SetOut(nil)
		roleTuneCmd.SetErr(nil)
		roleTuneCmd.SetIn(nil)
	})
	err = runTune(roleTuneCmd, args)
	return out.String(), errBuf.String(), err
}

// auditRow builds one line of the agent audit log.
func auditRow(time, tool, args, decision, errText string) string {
	b, _ := json.Marshal(map[string]string{
		"time": time, "tool": tool, "args": args, "decision": decision, "error": errText,
	})
	return string(b) + "\n"
}

// writeAuditLog puts body into the test config folder's audit log.
func writeAuditLog(t *testing.T, configDir, body string) {
	t.Helper()
	put(t, filepath.Join(configDir, "agent-audit.jsonl"), body)
}

// findingsLog builds an audit log with three edit-not-found and four blocked
// rows, all inside the default 30-day window around tuneTestNow.
func findingsLog() string {
	var b strings.Builder
	for i := 0; i < 3; i++ {
		b.WriteString(auditRow(fmt.Sprintf("2026-12-20T10:0%d:00Z", i), "edit_file", `{"path":"x.go"}`, "error", "old text not found in x.go"))
	}
	for i := 0; i < 4; i++ {
		b.WriteString(auditRow(fmt.Sprintf("2026-12-21T10:0%d:00Z", i), "run_command", `{"command":"rm -rf /"}`, "blocked", ""))
	}
	return b.String()
}

func TestTuneCmdShowsFindingsDiffAndSavesWithYes(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "roles", "sql.yaml"), sqlRoleYAML)
	writeAuditLog(t, configDir, findingsLog())

	out, log, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	want := "4x blocked: {\"command\":\"rm -rf /\"}\n" +
		"3x edit-not-found: old text not found in x.go\n" +
		"\n" +
		"--- a/sql\n" +
		"+++ b/sql\n" +
		"@@ -1,2 +1,6 @@\n" +
		" You are a SQL expert.\n" +
		" Answer with SQL only.\n" +
		"+\n" +
		"+# Learned from your own runs\n" +
		"+- Do not retry what a rule blocks; say what was blocked.\n" +
		"+- Read the file again right before editing it, so the old text matches the current content.\n" +
		"\\ No newline at end of file\n" +
		"saved role \"sql\"\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if log != "" {
		t.Errorf("stderr = %q, want empty", log)
	}
	r, err := roles.Load("sql")
	if err != nil {
		t.Fatal(err)
	}
	if r.System != sqlTunedSystem {
		t.Errorf("system = %q, want %q", r.System, sqlTunedSystem)
	}
	if r.Model != "fast-model" || r.Temperature == nil || *r.Temperature != 0.2 || len(r.Tools) != 1 || r.Tools[0] != "read_file" {
		t.Errorf("the rest of the role changed: %+v", r)
	}
}

func TestTuneCmdResolvesTheRole(t *testing.T) {
	_, configDir := agentSandbox(t)
	rolePath := filepath.Join(configDir, "roles", "sql.yaml")
	reset := func() { put(t, rolePath, sqlRoleYAML) }
	writeAuditLog(t, configDir, findingsLog())

	// The --role flag is used when there is no argument.
	reset()
	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true, role: "sql"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "saved role \"sql\"\n") {
		t.Errorf("stdout = %q", out)
	}

	// The config default is used when neither an argument nor --role names a role.
	reset()
	oldDefault := cfg.DefaultRole
	cfg.DefaultRole = "sql"
	t.Cleanup(func() { cfg.DefaultRole = oldDefault })
	out, _, err = tuneRun(t, tuneOpts{days: 30, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "saved role \"sql\"\n") {
		t.Errorf("stdout = %q", out)
	}
	cfg.DefaultRole = oldDefault // so the next subcase sees no default

	// Without any of the three, the error explains how to create a role.
	_, _, err = tuneRun(t, tuneOpts{days: 30, yes: true})
	wantErr := "no role to tune: pass a role name, select one with --role, or set a default role in the config; create a role with lt role add <name>"
	if err == nil || err.Error() != wantErr {
		t.Errorf("err = %v, want %q", err, wantErr)
	}

	// An unknown role is reported as such.
	_, _, err = tuneRun(t, tuneOpts{days: 30, yes: true}, "nope")
	if err == nil || err.Error() != `role "nope" not found` {
		t.Errorf("err = %v", err)
	}
}

func TestTuneCmdAsksBeforeSaving(t *testing.T) {
	_, configDir := agentSandbox(t)
	rolePath := filepath.Join(configDir, "roles", "sql.yaml")
	writeAuditLog(t, configDir, findingsLog())
	oldStdin := stdinStatFunc
	stdinStatFunc = func() bool { return false }
	t.Cleanup(func() { stdinStatFunc = oldStdin })

	put(t, rolePath, sqlRoleYAML)
	out, _, err := tuneRun(t, tuneOpts{days: 30, in: strings.NewReader("y\n")}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Save this change to role \"sql\"? [y/N] ") {
		t.Errorf("the question is missing: %q", out)
	}
	if !strings.HasSuffix(out, "saved role \"sql\"\n") {
		t.Errorf("stdout = %q", out)
	}
	r, err := roles.Load("sql")
	if err != nil || r.System != sqlTunedSystem {
		t.Errorf("the role was not saved: %+v, %v", r, err)
	}

	put(t, rolePath, sqlRoleYAML)
	out, _, err = tuneRun(t, tuneOpts{days: 30, in: strings.NewReader("n\n")}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "not saved\n") {
		t.Errorf("stdout = %q", out)
	}
	r, err = roles.Load("sql")
	if err != nil || r.System != sqlBaseSystem {
		t.Errorf("a declined change must not be saved: %+v, %v", r, err)
	}
}

func TestTuneCmdWithoutATerminalChangesNothing(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "roles", "sql.yaml"), sqlRoleYAML)
	writeAuditLog(t, configDir, findingsLog())

	oldStdin := stdinStatFunc
	stdinStatFunc = func() bool { return true }
	t.Cleanup(func() { stdinStatFunc = oldStdin })
	out, _, err := tuneRun(t, tuneOpts{days: 30, in: strings.NewReader("y\n")}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "not a terminal; nothing saved (use --yes to save without asking)\n") {
		t.Errorf("stdout = %q", out)
	}
	r, err := roles.Load("sql")
	if err != nil || r.System != sqlBaseSystem {
		t.Errorf("the role changed without a terminal: %+v, %v", r, err)
	}
}

func TestTuneCmdBuiltinRoleSavesAUserCopy(t *testing.T) {
	_, configDir := agentSandbox(t)
	writeAuditLog(t, configDir, findingsLog())

	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "shell")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "4x blocked: {\"command\":\"rm -rf /\"}\n") {
		t.Errorf("the findings are missing: %q", out)
	}
	copyPath := filepath.Join(configDir, "roles", "shell.yaml")
	if !strings.HasSuffix(out, "shell is a built-in role; saved a user copy at "+copyPath+"\n") {
		t.Errorf("stdout = %q", out)
	}
	if _, err := os.Stat(copyPath); err != nil {
		t.Fatalf("no user copy was created: %v", err)
	}
	const shellBase = "You are a command-line expert. Answer concisely with correct, safe shell commands and brief explanations only when needed."
	want := shellBase +
		"\n\n# Learned from your own runs\n" +
		"- Do not retry what a rule blocks; say what was blocked.\n" +
		"- Read the file again right before editing it, so the old text matches the current content."
	r, err := roles.Load("shell")
	if err != nil || r.System != want {
		t.Errorf("the user copy holds %+v, %v", r, err)
	}
}

func TestTuneCmdUndoRemovesTheLearnedSection(t *testing.T) {
	_, configDir := agentSandbox(t)
	rolePath := filepath.Join(configDir, "roles", "sql.yaml")
	put(t, rolePath, sqlRoleYAML)
	writeAuditLog(t, configDir, findingsLog())
	if _, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql"); err != nil {
		t.Fatal(err)
	}

	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true, undo: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@@ -1,6 +1,2 @@") || !strings.Contains(out, "-# Learned from your own runs") {
		t.Errorf("the removal diff is wrong:\n%s", out)
	}
	if !strings.HasSuffix(out, "saved role \"sql\"\n") {
		t.Errorf("stdout = %q", out)
	}
	r, err := roles.Load("sql")
	if err != nil {
		t.Fatal(err)
	}
	if r.System != strings.TrimRight(sqlBaseSystem, "\n") {
		t.Errorf("system after undo = %q", r.System)
	}

	out, _, err = tuneRun(t, tuneOpts{days: 30, yes: true, undo: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if out != "role \"sql\" has no learned section to remove\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestTuneCmdWithNoFindings(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "roles", "sql.yaml"), sqlRoleYAML)
	// Two occurrences stay below the threshold of three.
	writeAuditLog(t, configDir,
		auditRow("2026-12-20T10:00:00Z", "run_command", `{"command":"rm -rf /"}`, "blocked", "")+
			auditRow("2026-12-20T10:01:00Z", "run_command", `{"command":"rm -rf /"}`, "blocked", ""))

	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if out != "no findings in the last 30 days\n" {
		t.Errorf("stdout = %q", out)
	}
	out, _, err = tuneRun(t, tuneOpts{days: 0, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if out != "no findings in the audit log\n" {
		t.Errorf("stdout = %q", out)
	}
	r, err := roles.Load("sql")
	if err != nil || r.System != sqlBaseSystem {
		t.Errorf("the role changed: %+v, %v", r, err)
	}
}

func TestTuneCmdNothingNew(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "roles", "sql.yaml"), sqlRoleYAML)
	writeAuditLog(t, configDir, findingsLog())
	if _, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql"); err != nil {
		t.Fatal(err)
	}

	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	want := "4x blocked: {\"command\":\"rm -rf /\"}\n" +
		"3x edit-not-found: old text not found in x.go\n" +
		"role \"sql\" already contains these learnings; nothing to change\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestTuneCmdWithoutAnAuditLog(t *testing.T) {
	_, configDir := agentSandbox(t)

	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "shell")
	if err != nil {
		t.Fatal(err)
	}
	want := "no audit log at " + filepath.Join(configDir, "agent-audit.jsonl") + " yet; run the agent a few times first\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestTuneCmdDaysWindow(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "roles", "sql.yaml"), sqlRoleYAML)
	var b strings.Builder
	for i := 0; i < 3; i++ {
		b.WriteString(auditRow(fmt.Sprintf("2026-11-01T10:0%d:00Z", i), "run_command", `{"command":"rm -rf /"}`, "blocked", ""))
	}
	for i := 0; i < 3; i++ {
		b.WriteString(auditRow(fmt.Sprintf("2026-12-20T10:0%d:00Z", i), "edit_file", `{"path":"x.go"}`, "error", "old text not found in x.go"))
	}
	writeAuditLog(t, configDir, b.String())

	// 2026-11-01 is outside the 30-day window around tuneTestNow.
	out, _, err := tuneRun(t, tuneOpts{days: 30, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "3x edit-not-found: old text not found in x.go\n") {
		t.Errorf("stdout = %q", out)
	}

	// Inside the 60-day window both findings appear, tied counts by ID.
	out, _, err = tuneRun(t, tuneOpts{days: 60, yes: true}, "sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "3x blocked: {\"command\":\"rm -rf /\"}\n") {
		t.Errorf("stdout = %q", out)
	}
}
