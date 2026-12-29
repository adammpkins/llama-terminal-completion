package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/rituals"
	"github.com/spf13/cobra"
)

// ritualDueWindow is how long one run-due keeps starting rituals. With the
// ritual started last it stays under the two hours after which another run-due
// takes the lock over.
const ritualDueWindow = 80 * time.Minute

// ritualLogKeep is how many log files of one ritual are kept.
const ritualLogKeep = 20

var (
	ritualAt    string
	ritualWrite bool
	ritualDir   string
	ritualForce bool
	ritualRaw   bool
	ritualEvery int
)

// ritualNow is the clock; tests replace it.
var ritualNow = time.Now

// ritualExec starts the child lt process that performs one ritual run.
// Tests replace it with a recorder that never starts a real process.
var ritualExec = func(exe, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

var ritualCmd = &cobra.Command{
	Use:   "ritual",
	Short: "Run prompts on a schedule",
	Long: `Run prompts on a schedule.

A ritual reruns one unattended "lt ci" task in a fixed folder. There is no
daemon: the operating system calls "lt ritual run-due" on a short interval,
and every ritual whose time has come runs once. Each run's JSON output is
kept under <config>/lt/rituals/<name>/ (the newest 20); "lt ritual log
<name>" shows the latest one.

Examples:
  lt ritual add nightly --at "daily 07:30" --dir C:\work\repo "Write the morning report"
  lt ritual list
  lt ritual run nightly
  lt ritual install`,
}

var ritualAddCmd = &cobra.Command{
	Use:   "add <name> <prompt>",
	Short: "Add a ritual: a prompt that runs on a schedule",
	Long: `Add a ritual: a prompt that runs on a schedule in a fixed folder.

The schedule is one of: "every 30m" (5m to 24h), "daily 07:30",
"weekdays 07:30", "weekly mon 09:00", "monthly 1 09:00". By default the
ritual runs in the current folder and may only read; --write lets it change
files. The ritual starts enabled.`,
	Args: cobra.ExactArgs(2),
	RunE: runRitualAdd,
}

var ritualListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the rituals and when they run next",
	Args:  cobra.NoArgs,
	RunE:  runRitualList,
}

var ritualRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "Remove a ritual",
	Args:  cobra.ExactArgs(1),
	RunE:  runRitualRemove,
}

var ritualEnableCmd = &cobra.Command{
	Use:   "enable <name>",
	Short: "Turn a ritual on",
	Args:  cobra.ExactArgs(1),
	RunE:  func(cmd *cobra.Command, args []string) error { return runRitualSetEnabled(cmd, args, true) },
}

var ritualDisableCmd = &cobra.Command{
	Use:   "disable <name>",
	Short: "Turn a ritual off",
	Args:  cobra.ExactArgs(1),
	RunE:  func(cmd *cobra.Command, args []string) error { return runRitualSetEnabled(cmd, args, false) },
}

var ritualRunCmd = &cobra.Command{
	Use:   "run <name>",
	Short: "Run one ritual now",
	Long:  "Run one ritual now, even when it is off. The result goes to standard output; the run is logged like a scheduled one.",
	Args:  cobra.ExactArgs(1),
	RunE:  runRitualRun,
}

var ritualRunDueCmd = &cobra.Command{
	Use:   "run-due",
	Short: "Run every ritual that is due now",
	Long: `Run every ritual that is due now.

Called by the operating system's scheduler, so it prints nothing when
nothing is due and always exits 0: a failing ritual does not stop the rest
and must not alarm the scheduler. Check "lt ritual list" and "lt ritual log
<name>" for the results.`,
	Args: cobra.NoArgs,
	RunE: runRitualDue,
}

var ritualInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Print the command that registers the periodic run-due call",
	Long:  "Print the command that registers the periodic \"lt ritual run-due\" call with the operating system, and what it does. It does not run it.",
	Args:  cobra.NoArgs,
	RunE:  runRitualInstall,
}

var ritualLogCmd = &cobra.Command{
	Use:   "log <name>",
	Short: "Show the result of a ritual's latest run",
	Long:  "Show the result or the error of a ritual's latest run. --raw prints the log file as it is.",
	Args:  cobra.ExactArgs(1),
	RunE:  runRitualLog,
}

func init() {
	f := ritualAddCmd.Flags()
	f.StringVar(&ritualAt, "at", "", `When to run: "every 30m", "daily 07:30", "weekdays 07:30", "weekly mon 09:00", "monthly 1 09:00"`)
	f.BoolVar(&ritualWrite, "write", false, "Let the ritual change files in its folder")
	f.StringVar(&ritualDir, "dir", "", "Folder the ritual runs in (default: the current folder)")
	f.BoolVar(&ritualForce, "force", false, "Replace an existing ritual with the same name")
	ritualLogCmd.Flags().BoolVar(&ritualRaw, "raw", false, "Print the log file as it is")
	ritualInstallCmd.Flags().IntVar(&ritualEvery, "every", 10, "How often the scheduler wakes lt, in minutes (1-59)")
	ritualCmd.AddCommand(ritualAddCmd, ritualListCmd, ritualRemoveCmd, ritualEnableCmd, ritualDisableCmd, ritualRunCmd, ritualRunDueCmd, ritualInstallCmd, ritualLogCmd)
	rootCmd.AddCommand(ritualCmd)
}

// ritualFind loads the store and returns the ritual named name. Finding it
// in the store also proves the name is safe to use in a path: the store only
// holds names that passed the check in internal/rituals.
func ritualFind(name string) (rituals.Ritual, error) {
	path, err := rituals.Path()
	if err != nil {
		return rituals.Ritual{}, err
	}
	all, err := rituals.Load(path)
	if err != nil {
		return rituals.Ritual{}, err
	}
	for _, r := range all {
		if r.Name == name {
			return r, nil
		}
	}
	return rituals.Ritual{}, fmt.Errorf("ritual %q not found", name)
}

// ritualLogsDir returns the folder that holds the log files of one ritual.
func ritualLogsDir(name string) (string, error) {
	path, err := rituals.Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "rituals", name), nil
}

// runRitualOnce runs one ritual now. It starts lt ci in the ritual's folder
// with the prompt on standard input, saves the child's JSON output as a log
// file, keeps only the newest ritualLogKeep logs, and records the run in the
// store by loading it again first, so an edit made meanwhile is not lost.
// It returns the exit code and the closing line of the log, when there is
// one. A missing folder counts as a failed run with a log saying so.
func runRitualOnce(r rituals.Ritual) (int, *ciDone, error) {
	start := ritualNow()
	logDir, err := ritualLogsDir(r.Name)
	if err != nil {
		return 1, nil, err
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return 1, nil, fmt.Errorf("create log folder %s: %w", logDir, err)
	}
	tmp, err := os.CreateTemp(logDir, ".run-*.tmp")
	if err != nil {
		return 1, nil, fmt.Errorf("create log file: %w", err)
	}
	tmpName := tmp.Name()
	fail := func(err error) (int, *ciDone, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return 1, nil, err
	}
	count := &countingWriter{w: tmp}
	var runErr error
	if _, serr := os.Stat(r.Dir); serr != nil {
		runErr = fmt.Errorf("folder %s does not exist", r.Dir)
	} else {
		exe, eerr := ltProgram()
		if eerr != nil {
			return fail(fmt.Errorf("locate lt executable: %w", eerr))
		}
		args := []string{"ci", "--json"}
		if r.Write {
			args = append(args, "--write")
		}
		if cfgFile != "" {
			args = append(args, "--config", cfgFile)
		}
		args = append(args, "--timeout", "30m", "-")
		runErr = ritualExec(exe, r.Dir, strings.NewReader(r.Prompt), count, io.Discard, args...)
	}
	if count.n == 0 {
		msg := "child printed nothing"
		if runErr != nil {
			msg = runErr.Error()
		}
		done := &ciDone{Type: "done", OK: false, Error: msg, Changed: []string{}}
		data, merr := json.Marshal(done)
		if merr != nil {
			return fail(merr)
		}
		if _, werr := tmp.Write(append(data, '\n')); werr != nil {
			return fail(werr)
		}
	}
	if cerr := tmp.Close(); cerr != nil && runErr == nil {
		runErr = cerr
	}
	final, ferr := finalLogPath(logDir, start)
	if ferr != nil {
		return fail(ferr)
	}
	if rerr := os.Rename(tmpName, final); rerr != nil {
		return fail(fmt.Errorf("save log %s: %w", final, rerr))
	}
	if perr := pruneRitualLogs(logDir); perr != nil {
		return 1, nil, perr
	}
	exit := 0
	if runErr != nil {
		exit = ritualExitCode(runErr)
	}
	if serr := recordRitualRun(r.Name, start, exit); serr != nil {
		return exit, nil, serr
	}
	done, _ := readLastDone(final)
	return exit, done, nil
}

// recordRitualRun saves the outcome of a run in the store. It loads the file
// again first, so an edit the user made while the ritual ran is not lost.
func recordRitualRun(name string, at time.Time, exit int) error {
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	all, err := rituals.Load(path)
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].Name == name {
			all[i].LastRun = at
			all[i].LastExit = exit
			return rituals.Save(path, all[i])
		}
	}
	return fmt.Errorf("ritual %q not found", name)
}

// ritualExitCode turns a child failure into an exit code: the child's own
// code when it ran, 1 when it never started.
func ritualExitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 1
}

// countingWriter counts the bytes written through it.
type countingWriter struct {
	w io.Writer
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// finalLogPath picks the name of the new log file: <yyyymmdd-hhmmss>.jsonl,
// with a zero-padded suffix when a run earlier in the same second took it.
func finalLogPath(dir string, at time.Time) (string, error) {
	base := at.Format("20060102-150405")
	name := base + ".jsonl"
	for i := 2; ; i++ {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s-%02d.jsonl", base, i)
	}
}

// ritualLogKey splits a log file name into its starting second and the
// position of the run within that second: the plain name is position 1, a
// "-NN" suffix is position NN. Both parts order chronologically.
func ritualLogKey(name string) (string, int) {
	base := strings.TrimSuffix(name, ".jsonl")
	pos := 1
	if strings.Count(base, "-") == 2 {
		if n, err := strconv.Atoi(base[strings.LastIndexByte(base, '-')+1:]); err == nil {
			pos = n
		}
	}
	return base, pos
}

// olderLog reports whether log file a started before log file b.
func olderLog(a, b string) bool {
	ba, pa := ritualLogKey(a)
	bb, pb := ritualLogKey(b)
	if ba != bb {
		return ba < bb
	}
	return pa < pb
}

// pruneRitualLogs deletes the oldest log files of one ritual beyond the
// newest ritualLogKeep.
func pruneRitualLogs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read log folder %s: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			names = append(names, e.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool { return olderLog(names[i], names[j]) })
	for _, n := range names[:max(0, len(names)-ritualLogKeep)] {
		if err := os.Remove(filepath.Join(dir, n)); err != nil {
			return fmt.Errorf("delete old log %s: %w", n, err)
		}
	}
	return nil
}

// readLastDone returns the closing done line of a log file.
func readLastDone(path string) (*ciDone, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var d ciDone
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			return nil, fmt.Errorf("last line of %s is not JSON: %w", path, err)
		}
		if d.Type != "done" {
			return nil, fmt.Errorf("last line of %s is not a done line", path)
		}
		return &d, nil
	}
	return nil, fmt.Errorf("log file %s is empty", path)
}

// newestRitualLog returns the path of the newest log file in dir.
func newestRitualLog(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("ritual has no log yet: run it with lt ritual run")
		}
		return "", fmt.Errorf("read log folder %s: %w", dir, err)
	}
	var newest string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if newest == "" || olderLog(newest, e.Name()) {
			newest = e.Name()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("ritual has no log yet: run it with lt ritual run")
	}
	return filepath.Join(dir, newest), nil
}

// runRitualAdd adds or replaces one ritual and shows when it will run next.
func runRitualAdd(cmd *cobra.Command, args []string) error {
	name, prompt := args[0], args[1]
	if ritualAt == "" {
		return errors.New(`--at is required: when to run, e.g. --at "daily 07:30"`)
	}
	sched, err := rituals.ParseSchedule(ritualAt)
	if err != nil {
		return err
	}
	dir := ritualDir
	if dir == "" {
		dir, err = os.Getwd()
		if err != nil {
			return fmt.Errorf("current folder: %w", err)
		}
	} else {
		dir, err = filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", ritualDir, err)
		}
	}
	if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
		return fmt.Errorf("folder %s does not exist", dir)
	}
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	all, err := rituals.Load(path)
	if err != nil {
		return err
	}
	verb := "added"
	for _, r := range all {
		if r.Name == name {
			if !ritualForce {
				return fmt.Errorf("ritual %q already exists: use --force to replace it", name)
			}
			verb = "replaced"
		}
	}
	now := ritualNow()
	r := rituals.Ritual{Name: name, Prompt: prompt, Schedule: ritualAt, Dir: dir, Write: ritualWrite, Enabled: true, CreatedAt: now}
	if err := rituals.Save(path, r); err != nil {
		return err
	}
	mode := "read-only"
	if ritualWrite {
		mode = "write"
	}
	w := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(w, "%s ritual %q (%s, %s, %s)\n", verb, name, ritualAt, dir, mode)
	next := sched.Next(now)
	times := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		times = append(times, next.Format("2006-01-02 15:04"))
		next = sched.Next(next)
	}
	_, _ = fmt.Fprintf(w, "next runs: %s\n", strings.Join(times, ", "))
	everRun := false
	for _, r := range all {
		if !r.LastRun.IsZero() {
			everRun = true
		}
	}
	if !everRun {
		_, _ = fmt.Fprintln(w, "no ritual has run yet: register the scheduler with lt ritual install")
	}
	return nil
}

// runRitualList prints every ritual: name, schedule, next run, last run,
// last result, folder, read-only or write, and on or off.
func runRitualList(cmd *cobra.Command, _ []string) error {
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	all, err := rituals.Load(path)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if len(all) == 0 {
		_, _ = fmt.Fprintln(w, `no rituals: add one with lt ritual add <name> --at "<schedule>" "<prompt>"`)
		return nil
	}
	now := ritualNow()
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tSCHEDULE\tNEXT RUN\tLAST RUN\tRESULT\tFOLDER\tMODE\tSTATE")
	for _, r := range all {
		nextStr := "-"
		if next, err := r.Next(now.Location()); err == nil {
			nextStr = next.Format("2006-01-02 15:04")
		}
		lastStr, resStr := "never", "never"
		if !r.LastRun.IsZero() {
			lastStr = r.LastRun.Format("2006-01-02 15:04")
			resStr = "ok"
			if r.LastExit != 0 {
				resStr = fmt.Sprintf("exit %d", r.LastExit)
			}
		}
		mode := "read-only"
		if r.Write {
			mode = "write"
		}
		state := "off"
		if r.Enabled {
			state = "on"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Schedule, nextStr, lastStr, resStr, r.Dir, mode, state)
	}
	return tw.Flush()
}

// runRitualRemove deletes the named ritual.
func runRitualRemove(cmd *cobra.Command, args []string) error {
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	if err := rituals.Remove(path, args[0]); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "removed ritual %q\n", args[0])
	return nil
}

// runRitualSetEnabled turns the named ritual on or off.
func runRitualSetEnabled(cmd *cobra.Command, args []string, enabled bool) error {
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	all, err := rituals.Load(path)
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].Name == args[0] {
			if enabled && !all[i].Enabled {
				all[i].CreatedAt = ritualNow()
			}
			all[i].Enabled = enabled
			if err := rituals.Save(path, all[i]); err != nil {
				return err
			}
			verb := "disabled"
			if enabled {
				verb = "enabled"
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s ritual %q\n", verb, args[0])
			return nil
		}
	}
	return fmt.Errorf("ritual %q not found", args[0])
}

// runRitualRun runs one ritual now and shows its result.
func runRitualRun(cmd *cobra.Command, args []string) error {
	r, err := ritualFind(args[0])
	if err != nil {
		return err
	}
	exit, done, err := runRitualOnce(r)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if exit == 0 {
		_, _ = fmt.Fprintf(w, "%s: ok\n", r.Name)
		if done != nil && strings.TrimSpace(done.Result) != "" {
			_, _ = fmt.Fprintln(w, strings.TrimSpace(done.Result))
		}
		return nil
	}
	_, _ = fmt.Fprintf(w, "%s: failed (exit %d)\n", r.Name, exit)
	if done != nil && done.Error != "" {
		_, _ = fmt.Fprintln(w, done.Error)
	}
	return fmt.Errorf("ritual %q failed (exit %d)", r.Name, exit)
}

// runRitualDue runs every ritual that is due, one after the other. It takes
// the lock first: another run-due in progress ends this one silently.
func runRitualDue(cmd *cobra.Command, _ []string) error {
	path, err := rituals.Path()
	if err != nil {
		return err
	}
	unlock, ok, err := rituals.Lock(path)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer unlock()
	all, err := rituals.Load(path)
	if err != nil {
		return err
	}
	start := ritualNow()
	due := rituals.Due(all, start)
	if len(due) == 0 {
		return nil
	}
	w := cmd.OutOrStdout()
	for _, r := range due {
		if ritualNow().Sub(start) > ritualDueWindow {
			break // the rest is still due at the next call
		}
		exit, done, err := runRitualOnce(r)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(w, "%s: %v\n", r.Name, err)
		case exit == 0:
			_, _ = fmt.Fprintf(w, "%s: ok\n", r.Name)
		default:
			line := fmt.Sprintf("%s: failed (exit %d)", r.Name, exit)
			if done != nil && done.Error != "" {
				line += ": " + done.Error
			}
			_, _ = fmt.Fprintln(w, line)
		}
	}
	return nil
}

// runRitualInstall prints the command that registers the periodic run-due
// call with the operating system, and what it does. It never runs it.
func runRitualInstall(cmd *cobra.Command, _ []string) error {
	exe, err := ltProgram()
	if err != nil {
		return fmt.Errorf("locate lt executable: %w", err)
	}
	command, note, err := rituals.InstallCommand(runtime.GOOS, exe, ritualEvery)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(w, command)
	_, _ = fmt.Fprintln(w, note)
	if cfgFile != "" {
		_, _ = fmt.Fprintln(w, "it reads the default config file, not the one you named with --config")
	}
	return nil
}

// runRitualLog shows the result or the error of a ritual's latest run.
func runRitualLog(cmd *cobra.Command, args []string) error {
	name := args[0]
	if _, err := ritualFind(name); err != nil {
		return err
	}
	dir, err := ritualLogsDir(name)
	if err != nil {
		return err
	}
	f, err := newestRitualLog(dir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return fmt.Errorf("read log %s: %w", f, err)
	}
	w := cmd.OutOrStdout()
	if ritualRaw {
		_, _ = w.Write(data)
		return nil
	}
	done, err := readLastDone(f)
	if err != nil {
		return err
	}
	if done.OK {
		_, _ = fmt.Fprintln(w, strings.TrimSpace(done.Result))
		return nil
	}
	if done.Error != "" {
		_, _ = fmt.Fprintf(w, "failed: %s\n", done.Error)
	} else {
		_, _ = fmt.Fprintln(w, "failed")
	}
	return nil
}
