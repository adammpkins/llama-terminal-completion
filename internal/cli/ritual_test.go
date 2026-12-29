package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/rituals"
)

// ritualTestNow is the frozen clock most ritual tests pin ritualNow to:
// Tuesday 2026-12-29 10:15:00 UTC.
func ritualTestNow() time.Time {
	return time.Date(2026, 12, 29, 10, 15, 0, 0, time.UTC)
}

// freezeRitualClock pins ritualNow to at until the test ends.
func freezeRitualClock(t *testing.T, at time.Time) {
	t.Helper()
	old := ritualNow
	ritualNow = func() time.Time { return at }
	t.Cleanup(func() { ritualNow = old })
}

// resetRitualFlags restores the ritual flag variables after the test.
func resetRitualFlags(t *testing.T) {
	t.Helper()
	at, write, dir, force, raw, every := ritualAt, ritualWrite, ritualDir, ritualForce, ritualRaw, ritualEvery
	t.Cleanup(func() {
		ritualAt, ritualWrite, ritualDir, ritualForce, ritualRaw, ritualEvery = at, write, dir, force, raw, every
	})
}

// ritual runs one lt ritual command through the real command tree and
// returns what it printed on standard output. Cobra keeps flag values
// between Execute calls in one process, so the helper restores the flag
// defaults afterwards.
func ritual(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, discard bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&discard)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	rootCmd.SetOut(nil)
	rootCmd.SetErr(nil)
	rootCmd.SetArgs(nil)
	ritualAt, ritualWrite, ritualDir, ritualForce, ritualRaw, ritualEvery = "", false, "", false, false, 10
	return out.String(), err
}

// ritualExecCall is one recorded start of the child lt process.
type ritualExecCall struct {
	exe   string
	dir   string
	stdin string
	args  []string
}

// recordRitualExec replaces the child starter with a recorder: each start is
// appended to calls and the given lines are written to the child's stdout.
func recordRitualExec(t *testing.T, calls *[]ritualExecCall, lines ...string) {
	t.Helper()
	old := ritualExec
	ritualExec = func(exe, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
		b, _ := io.ReadAll(stdin)
		*calls = append(*calls, ritualExecCall{exe: exe, dir: dir, stdin: string(b), args: args})
		for _, l := range lines {
			_, _ = io.WriteString(stdout, l+"\n")
		}
		return nil
	}
	t.Cleanup(func() { ritualExec = old })
}

// seedRitual writes one ritual straight into the store.
func seedRitual(t *testing.T, r rituals.Ritual) {
	t.Helper()
	path, err := rituals.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := rituals.Save(path, r); err != nil {
		t.Fatal(err)
	}
}

// storeRituals reads the store back.
func storeRituals(t *testing.T) []rituals.Ritual {
	t.Helper()
	path, err := rituals.Path()
	if err != nil {
		t.Fatal(err)
	}
	all, err := rituals.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// entryNames lists the file names in dir, sorted.
func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// synthDoneLine is the closing line runRitualOne writes when the child
// printed nothing: a failed done line carrying errText.
func synthDoneLine(t *testing.T, errText string) string {
	t.Helper()
	b, err := json.Marshal(ciDone{Type: "done", OK: false, Error: errText, Changed: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func TestRitualCmdAdd(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	out, err := ritual(t, "ritual", "add", "nightly", "--at", "daily 07:30", "Write the morning report")
	if err != nil {
		t.Fatal(err)
	}
	want := "added ritual \"nightly\" (daily 07:30, " + cwd + ", read-only)\n" +
		"next runs: 2026-12-30 07:30, 2026-12-31 07:30, 2027-01-01 07:30\n" +
		"no ritual has run yet: register the scheduler with lt ritual install\n"
	if out != want {
		t.Errorf("add = %q, want %q", out, want)
	}
	all := storeRituals(t)
	if len(all) != 1 {
		t.Fatalf("store has %d rituals, want 1: %+v", len(all), all)
	}
	r := all[0]
	if r.Name != "nightly" || r.Prompt != "Write the morning report" || r.Schedule != "daily 07:30" || r.Dir != cwd || r.Write || !r.Enabled || r.CreatedAt.IsZero() {
		t.Errorf("stored ritual = %+v", r)
	}

	if out, err := ritual(t, "ritual", "add", "nightly", "--at", "daily 08:00", "again"); err == nil || err.Error() != `ritual "nightly" already exists: use --force to replace it` {
		t.Errorf("duplicate add: out %q, err %v", out, err)
	}

	later := r.CreatedAt.Add(48 * time.Hour)
	freezeRitualClock(t, later)
	out, err = ritual(t, "ritual", "add", "nightly", "--at", "weekdays 07:30", "--force", "Write the weekday report")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "replaced ritual \"nightly\" (weekdays 07:30, "+cwd+", read-only)") {
		t.Errorf("force add = %q", out)
	}
	all = storeRituals(t)
	if all[0].Prompt != "Write the weekday report" || all[0].Schedule != "weekdays 07:30" || !all[0].CreatedAt.Equal(later) || len(rituals.Due(all, later)) != 0 {
		t.Errorf("forced ritual = %+v, want the new prompt, counted from now on", all[0])
	}

	freezeRitualClock(t, ritualTestNow())
	work := t.TempDir()
	out, err = ritual(t, "ritual", "add", "builder", "--at", "every 30m", "--write", "--dir", work, "Build it")
	if err != nil {
		t.Fatal(err)
	}
	want = "added ritual \"builder\" (every 30m, " + work + ", write)\n" +
		"next runs: 2026-12-29 10:45, 2026-12-29 11:15, 2026-12-29 11:45\n" +
		"no ritual has run yet: register the scheduler with lt ritual install\n"
	if out != want {
		t.Errorf("write add = %q, want %q", out, want)
	}

	if out, err := ritual(t, "ritual", "add", "x", "no schedule"); err == nil || err.Error() != `--at is required: when to run, e.g. --at "daily 07:30"` {
		t.Errorf("missing --at: out %q, err %v", out, err)
	}
	if out, err := ritual(t, "ritual", "add", "x", "--at", "soon", "p"); err == nil || !strings.Contains(err.Error(), `invalid schedule "soon"`) {
		t.Errorf("bad schedule: out %q, err %v", out, err)
	}
	gone := filepath.Join(cwd, "gone-add")
	if out, err := ritual(t, "ritual", "add", "x", "--at", "daily 07:30", "--dir", gone, "p"); err == nil || err.Error() != fmt.Sprintf("folder %s does not exist", gone) {
		t.Errorf("missing folder: out %q, err %v", out, err)
	}
	if all := storeRituals(t); len(all) != 2 || all[0].Name != "builder" || all[1].Name != "nightly" {
		t.Errorf("failed adds changed the store: %+v", all)
	}

	seedRitual(t, rituals.Ritual{Name: "oldie", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now.Add(-24 * time.Hour), LastRun: now.Add(-time.Hour)})
	out, err = ritual(t, "ritual", "add", "fresh", "--at", "daily 07:30", "p")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "install") {
		t.Errorf("add reminded about install although a ritual has run:\n%s", out)
	}
}

func TestRitualCmdList(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	out, err := ritual(t, "ritual", "list")
	if err != nil {
		t.Fatal(err)
	}
	if out != "no rituals: add one with lt ritual add <name> --at \"<schedule>\" \"<prompt>\"\n" {
		t.Errorf("empty list = %q", out)
	}

	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now})
	seedRitual(t, rituals.Ritual{Name: "builder", Prompt: "p", Schedule: "every 30m", Dir: cwd, Write: true, Enabled: true, CreatedAt: now.Add(-time.Hour), LastRun: now.Add(-30 * time.Minute), LastExit: 2})
	seedRitual(t, rituals.Ritual{Name: "sleepy", Prompt: "p", Schedule: "weekly mon 09:00", Dir: cwd, Enabled: false, CreatedAt: now})

	out, err = ritual(t, "ritual", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("list = %q", out)
	}
	rows := [][]string{
		{"NAME", "SCHEDULE", "NEXT", "RUN", "LAST", "RUN", "RESULT", "FOLDER", "MODE", "STATE"},
		{"builder", "every", "30m", "2026-12-29", "10:15", "2026-12-29", "09:45", "exit", "2", cwd, "write", "on"},
		{"nightly", "daily", "07:30", "2026-12-30", "07:30", "never", "never", cwd, "read-only", "on"},
		{"sleepy", "weekly", "mon", "09:00", "2027-01-04", "09:00", "never", "never", cwd, "read-only", "off"},
	}
	for i, wantRow := range rows {
		got := strings.Fields(lines[i])
		if strings.Join(got, "|") != strings.Join(wantRow, "|") {
			t.Errorf("row %d = %q, want %q", i, lines[i], strings.Join(wantRow, " "))
		}
	}
}

func TestRitualCmdRemove(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: ritualTestNow()})

	out, err := ritual(t, "ritual", "remove", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "removed ritual \"nightly\"\n" {
		t.Errorf("remove = %q", out)
	}
	if all := storeRituals(t); len(all) != 0 {
		t.Errorf("store after remove = %+v", all)
	}
	if out, err := ritual(t, "ritual", "remove", "nightly"); err == nil || err.Error() != `ritual "nightly" not found` {
		t.Errorf("second remove: out %q, err %v", out, err)
	}
}

func TestRitualCmdEnableDisable(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: ritualTestNow()})

	out, err := ritual(t, "ritual", "disable", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "disabled ritual \"nightly\"\n" {
		t.Errorf("disable = %q", out)
	}
	if all := storeRituals(t); all[0].Enabled {
		t.Error("ritual still enabled after disable")
	}
	out, err = ritual(t, "ritual", "enable", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "enabled ritual \"nightly\"\n" {
		t.Errorf("enable = %q", out)
	}
	if all := storeRituals(t); !all[0].Enabled {
		t.Error("ritual still disabled after enable")
	}
	if out, err := ritual(t, "ritual", "enable", "ghost"); err == nil || err.Error() != `ritual "ghost" not found` {
		t.Errorf("enable ghost: out %q, err %v", out, err)
	}
}

func TestRitualCmdRun(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "Write the morning report", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})

	const started = `{"type":"started"}`
	const done = `{"type":"done","ok":true,"code":"ok","result":"Report ready.","error":"","tokens":12,"duration_ms":340,"changed":[]}`
	var calls []ritualExecCall
	recordRitualExec(t, &calls, started, done)

	out, err := ritual(t, "ritual", "run", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "nightly: ok\nReport ready.\n" {
		t.Errorf("run = %q", out)
	}
	const exe = testProgram
	if len(calls) != 1 {
		t.Fatalf("%d child starts, want 1: %+v", len(calls), calls)
	}
	call := calls[0]
	if call.exe != exe || call.dir != cwd || call.stdin != "Write the morning report" {
		t.Errorf("child start = %+v, want exe %q dir %q stdin %q", call, exe, cwd, "Write the morning report")
	}
	if strings.Join(call.args, " ") != "ci --json --timeout 30m -" {
		t.Errorf("child args = %v", call.args)
	}

	logDir := filepath.Join(configDir, "rituals", "nightly")
	data, err := os.ReadFile(filepath.Join(logDir, "20261229-101500.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != started+"\n"+done+"\n" {
		t.Errorf("log = %q", data)
	}
	all := storeRituals(t)
	if !all[0].LastRun.Equal(now) || all[0].LastExit != 0 {
		t.Errorf("after run: last_run = %v, last_exit = %d", all[0].LastRun, all[0].LastExit)
	}

	// A second run in the same second gets its own log file.
	out, err = ritual(t, "ritual", "run", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "nightly: ok\nReport ready.\n" {
		t.Errorf("second run = %q", out)
	}
	if names := entryNames(t, logDir); len(names) != 2 || names[0] != "20261229-101500-02.jsonl" || names[1] != "20261229-101500.jsonl" {
		t.Errorf("log files = %v", names)
	}
	if len(calls) != 2 {
		t.Errorf("%d child starts after two runs, want 2", len(calls))
	}
}

func TestRitualCmdRunPassesWrite(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	freezeRitualClock(t, ritualTestNow())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "builder", Prompt: "Build it", Schedule: "every 30m", Dir: cwd, Write: true, Enabled: true, CreatedAt: ritualTestNow().Add(-time.Hour)})
	var calls []ritualExecCall
	recordRitualExec(t, &calls, `{"type":"done","ok":true,"code":"ok","result":"built","error":"","tokens":1,"duration_ms":1,"changed":["x.txt"]}`)
	if _, err := ritual(t, "ritual", "run", "builder"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || strings.Join(calls[0].args, " ") != "ci --json --write --timeout 30m -" {
		t.Errorf("child args = %+v", calls)
	}
	for _, a := range calls[0].args {
		if a == "--allow-exec" {
			t.Error("--allow-exec must never be passed to a ritual run")
		}
	}
}

func TestRitualCmdRunFails(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})

	var calls []ritualExecCall
	old := ritualExec
	ritualExec = func(exe, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
		b, _ := io.ReadAll(stdin)
		calls = append(calls, ritualExecCall{exe: exe, dir: dir, stdin: string(b), args: args})
		// Not the go command: it may still write into the test's home folder afterwards.
		cmd := exec.Command("sh", "-c", "exit 2")
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", "exit 2")
		}
		cmd.Stderr = stderr
		return cmd.Run()
	}
	t.Cleanup(func() { ritualExec = old })

	out, err := ritual(t, "ritual", "run", "nightly")
	if err == nil || err.Error() != `ritual "nightly" failed (exit 2)` {
		t.Errorf("err = %v", err)
	}
	if out != "nightly: failed (exit 2)\nexit status 2\n" {
		t.Errorf("run = %q", out)
	}
	data, err := os.ReadFile(filepath.Join(configDir, "rituals", "nightly", "20261229-101500.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != synthDoneLine(t, "exit status 2") {
		t.Errorf("log = %q", data)
	}
	all := storeRituals(t)
	if !all[0].LastRun.Equal(now) || all[0].LastExit != 2 {
		t.Errorf("after failed run: last_run = %v, last_exit = %d", all[0].LastRun, all[0].LastExit)
	}
}

func TestRitualCmdRunChildNeverStarts(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})

	var calls []ritualExecCall
	old := ritualExec
	ritualExec = func(exe, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
		calls = append(calls, ritualExecCall{})
		return errors.New("spawn refused")
	}
	t.Cleanup(func() { ritualExec = old })

	out, err := ritual(t, "ritual", "run", "nightly")
	if err == nil || err.Error() != `ritual "nightly" failed (exit 1)` {
		t.Errorf("err = %v", err)
	}
	if out != "nightly: failed (exit 1)\nspawn refused\n" {
		t.Errorf("run = %q", out)
	}
	data, err := os.ReadFile(filepath.Join(configDir, "rituals", "nightly", "20261229-101500.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != synthDoneLine(t, "spawn refused") {
		t.Errorf("log = %q", data)
	}
	all := storeRituals(t)
	if all[0].LastExit != 1 {
		t.Errorf("last_exit = %d, want 1", all[0].LastExit)
	}
}

func TestRitualCmdRunMissingFolder(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(cwd, "gone")
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: gone, Enabled: true, CreatedAt: now.Add(-time.Hour)})
	var calls []ritualExecCall
	recordRitualExec(t, &calls, `{"type":"done","ok":true,"code":"ok","result":"r","error":"","tokens":0,"duration_ms":0,"changed":[]}`)

	out, err := ritual(t, "ritual", "run", "nightly")
	if err == nil || err.Error() != `ritual "nightly" failed (exit 1)` {
		t.Errorf("err = %v", err)
	}
	if out != fmt.Sprintf("nightly: failed (exit 1)\nfolder %s does not exist\n", gone) {
		t.Errorf("run = %q", out)
	}
	if len(calls) != 0 {
		t.Errorf("child started although the folder is gone: %+v", calls)
	}
	data, err := os.ReadFile(filepath.Join(configDir, "rituals", "nightly", "20261229-101500.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != synthDoneLine(t, fmt.Sprintf("folder %s does not exist", gone)) {
		t.Errorf("log = %q", data)
	}
}

func TestRitualCmdRunNotFound(t *testing.T) {
	agentSandbox(t)
	resetRitualFlags(t)
	var calls []ritualExecCall
	recordRitualExec(t, &calls)
	if out, err := ritual(t, "ritual", "run", "ghost"); err == nil || err.Error() != `ritual "ghost" not found` {
		t.Errorf("out %q, err %v", out, err)
	}
	if len(calls) != 0 {
		t.Errorf("child started for an unknown ritual: %+v", calls)
	}
}

func TestRitualCmdRunDue(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "later", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: now})
	seedRitual(t, rituals.Ritual{Name: "aaa", Prompt: "first", Schedule: "every 5m", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})
	seedRitual(t, rituals.Ritual{Name: "bbb", Prompt: "second", Schedule: "every 5m", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})
	seedRitual(t, rituals.Ritual{Name: "off", Prompt: "third", Schedule: "every 5m", Dir: cwd, Enabled: false, CreatedAt: now.Add(-time.Hour)})

	var calls []ritualExecCall
	old := ritualExec
	ritualExec = func(exe, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
		b, _ := io.ReadAll(stdin)
		calls = append(calls, ritualExecCall{stdin: string(b)})
		if string(b) == "first" {
			return errors.New("boom-a")
		}
		_, _ = io.WriteString(stdout, `{"type":"done","ok":true,"code":"ok","result":"second done","error":"","tokens":0,"duration_ms":0,"changed":[]}`+"\n")
		return nil
	}
	t.Cleanup(func() { ritualExec = old })

	out, err := ritual(t, "ritual", "run-due")
	if err != nil {
		t.Fatal(err)
	}
	if out != "aaa: failed (exit 1): boom-a\nbbb: ok\n" {
		t.Errorf("run-due = %q", out)
	}
	if len(calls) != 2 || calls[0].stdin != "first" || calls[1].stdin != "second" {
		t.Errorf("child starts = %+v", calls)
	}
	all := storeRituals(t)
	byName := map[string]rituals.Ritual{}
	for _, r := range all {
		byName[r.Name] = r
	}
	if byName["aaa"].LastExit != 1 || !byName["aaa"].LastRun.Equal(now) {
		t.Errorf("aaa after run-due = %+v", byName["aaa"])
	}
	if byName["bbb"].LastExit != 0 || !byName["bbb"].LastRun.Equal(now) {
		t.Errorf("bbb after run-due = %+v", byName["bbb"])
	}
	if !byName["later"].LastRun.IsZero() || !byName["off"].LastRun.IsZero() {
		t.Errorf("not-due or disabled ritual ran: %+v, %+v", byName["later"], byName["off"])
	}
	if _, err := os.Stat(filepath.Join(configDir, "rituals", "aaa", "20261229-101500.jsonl")); err != nil {
		t.Errorf("no log for the failed run: %v", err)
	}

	// Nothing is due on the next wake: the just-run rituals wait their
	// interval and the disabled one stays off.
	out, err = ritual(t, "ritual", "run-due")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("second run-due = %q, want nothing", out)
	}
	if len(calls) != 2 {
		t.Errorf("%d child starts after the second wake, want still 2", len(calls))
	}
}

func TestRitualCmdRunDueLockHeld(t *testing.T) {
	_, _ = agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	seedRitual(t, rituals.Ritual{Name: "dueone", Prompt: "p", Schedule: "every 5m", Dir: cwd, Enabled: true, CreatedAt: now.Add(-time.Hour)})
	var calls []ritualExecCall
	recordRitualExec(t, &calls, `{"type":"done","ok":true,"code":"ok","result":"r","error":"","tokens":0,"duration_ms":0,"changed":[]}`)

	path, err := rituals.Path()
	if err != nil {
		t.Fatal(err)
	}
	unlock, ok, err := rituals.Lock(path)
	if err != nil || !ok {
		t.Fatalf("test could not take the lock: ok %v, err %v", ok, err)
	}
	out, err := ritual(t, "ritual", "run-due")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("run-due with a held lock = %q, want silent", out)
	}
	if len(calls) != 0 {
		t.Errorf("a held lock still ran rituals: %+v", calls)
	}
	if all := storeRituals(t); !all[0].LastRun.IsZero() {
		t.Errorf("store changed behind a held lock: %+v", all[0])
	}
	unlock()

	out, err = ritual(t, "ritual", "run-due")
	if err != nil {
		t.Fatal(err)
	}
	if out != "dueone: ok\n" {
		t.Errorf("run-due after release = %q", out)
	}
}

func TestRitualCmdInstall(t *testing.T) {
	agentSandbox(t)
	resetRitualFlags(t)
	const exe = testProgram
	command, note, err := rituals.InstallCommand(runtime.GOOS, exe, 10)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ritual(t, "ritual", "install")
	if err != nil {
		t.Fatal(err)
	}
	if out != command+"\n"+note+"\n" {
		t.Errorf("install = %q, want %q", out, command+"\n"+note+"\n")
	}
	if !strings.Contains(command, "run-due") {
		t.Errorf("command does not register run-due: %q", command)
	}

	command5, note5, err := rituals.InstallCommand(runtime.GOOS, exe, 5)
	if err != nil {
		t.Fatal(err)
	}
	out, err = ritual(t, "ritual", "install", "--every", "5")
	if err != nil {
		t.Fatal(err)
	}
	if out != command5+"\n"+note5+"\n" {
		t.Errorf("install --every 5 = %q, want %q", out, command5+"\n"+note5+"\n")
	}

	if out, err := ritual(t, "ritual", "install", "--every", "0"); err == nil || err.Error() != "interval must be between 1 and 59 minutes, got 0" {
		t.Errorf("install --every 0: out %q, err %v", out, err)
	}
}

func TestRitualCmdLog(t *testing.T) {
	_, configDir := agentSandbox(t)
	resetRitualFlags(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	created := ritualTestNow().Add(-time.Hour)
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: created})
	seedRitual(t, rituals.Ritual{Name: "broken", Prompt: "p", Schedule: "daily 07:30", Dir: cwd, Enabled: true, CreatedAt: created})
	logDir := filepath.Join(configDir, "rituals")

	if out, err := ritual(t, "ritual", "log", "nightly"); err == nil || err.Error() != "ritual has no log yet: run it with lt ritual run" {
		t.Errorf("log without logs: out %q, err %v", out, err)
	}

	put(t, filepath.Join(logDir, "nightly", "20261229-090000.jsonl"), `{"type":"done","ok":false,"code":"fail","result":"","error":"older broke","tokens":0,"duration_ms":0,"changed":[]}`+"\n")
	rawNewest := `{"type":"started"}` + "\n" + `{"type":"done","ok":true,"code":"ok","result":"second","error":"","tokens":3,"duration_ms":9,"changed":[]}` + "\n"
	put(t, filepath.Join(logDir, "nightly", "20261229-100000.jsonl"), rawNewest)
	put(t, filepath.Join(logDir, "broken", "20261229-100000.jsonl"), `{"type":"done","ok":false,"code":"fail","result":"","error":"it broke","tokens":3,"duration_ms":9,"changed":[]}`+"\n")

	out, err := ritual(t, "ritual", "log", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if out != "second\n" {
		t.Errorf("log nightly = %q, want the newest result", out)
	}
	out, err = ritual(t, "ritual", "log", "broken")
	if err != nil {
		t.Fatal(err)
	}
	if out != "failed: it broke\n" {
		t.Errorf("log broken = %q", out)
	}

	out, err = ritual(t, "ritual", "log", "nightly", "--raw")
	if err != nil {
		t.Fatal(err)
	}
	if out != rawNewest {
		t.Errorf("--raw = %q, want the file as it is", out)
	}

	if out, err := ritual(t, "ritual", "log", "ghost"); err == nil || err.Error() != `ritual "ghost" not found` {
		t.Errorf("log ghost: out %q, err %v", out, err)
	}
}

func TestRitualKeepsOnlyTheNewestLogs(t *testing.T) {
	dir := t.TempDir()
	base := "20261229-101500"
	files := []string{"20260101-000000.jsonl", base + ".jsonl"}
	for i := 2; i <= 25; i++ {
		files = append(files, fmt.Sprintf("%s-%02d.jsonl", base, i))
	}
	for _, f := range files {
		put(t, filepath.Join(dir, f), "{}\n")
	}
	if err := pruneRitualLogs(dir); err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, 20)
	for i := 6; i <= 25; i++ {
		want = append(want, fmt.Sprintf("%s-%02d.jsonl", base, i))
	}
	got := entryNames(t, dir)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("kept %v, want %v", got, want)
	}
}

func TestRitualCmdEnableDoesNotRunAtOnce(t *testing.T) {
	agentSandbox(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	seedRitual(t, rituals.Ritual{Name: "nightly", Prompt: "p", Schedule: "daily 07:30", Dir: t.TempDir(), CreatedAt: now.Add(-240 * time.Hour), LastRun: now.Add(-200 * time.Hour)})
	if _, err := ritual(t, "ritual", "enable", "nightly"); err != nil {
		t.Fatal(err)
	}
	if due := rituals.Due(storeRituals(t), now); len(due) != 0 {
		t.Errorf("due right after enabling: %+v", due)
	}
	if due := rituals.Due(storeRituals(t), now.Add(24*time.Hour)); len(due) != 1 {
		t.Error("not due a day later")
	}
}

func TestRitualCmdRunDueLeavesTheRestForLater(t *testing.T) {
	agentSandbox(t)
	resetRitualFlags(t)
	now := ritualTestNow()
	freezeRitualClock(t, now)
	for _, name := range []string{"a", "b", "c"} {
		seedRitual(t, rituals.Ritual{Name: name, Prompt: "p", Schedule: "daily 07:30", Dir: t.TempDir(), Enabled: true, CreatedAt: now.Add(-48 * time.Hour)})
	}
	ran := 0
	old := ritualExec
	ritualExec = func(string, string, io.Reader, io.Writer, io.Writer, ...string) error {
		ran++
		freezeRitualClock(t, ritualNow().Add(45*time.Minute))
		return nil
	}
	t.Cleanup(func() { ritualExec = old })
	if _, err := ritual(t, "ritual", "run-due"); err != nil || ran != 2 {
		t.Errorf("%d rituals ran, %v; want 2", ran, err)
	}
}
