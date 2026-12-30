package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
	"github.com/adammpkins/llama-terminal-completion/internal/jobs"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/worktree"
)

// bgTimeout ends a job nobody watches.
const bgTimeout = 2 * time.Hour

var bgFlags struct {
	check     string
	allowExec bool
	wait      bool
	yes       bool
}

var bgCmd = &cobra.Command{
	Use:   "bg",
	Short: "Run the agent in the background, in its own worktree (experimental)",
	Long: `Give the agent a task and go on working (experimental).

A job gets a git worktree of its own, made from your last commit, and works
from the top of it. It changes files there and commits the result on its own
branch. It never merges, never pushes and does not work in your folder: you
look at the result and merge it, or drop it.

  lt bg start "fix the failing test" --check "go test ./..."
  lt bg list
  lt bg show <id>
  lt bg merge <id>

The first characters of an id are enough.`,
}

func init() {
	sub := func(use, short string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Args: args, RunE: run}
		bgCmd.AddCommand(c)
		return c
	}
	one := cobra.ExactArgs(1)
	start := sub("start <task>", "Start a job", cobra.MinimumNArgs(1), bgStart)
	start.Flags().StringVar(&bgFlags.check, "check", "", "command that must exit with 0 when the agent is done")
	start.Flags().BoolVar(&bgFlags.allowExec, "allow-exec", false, "let the agent run shell commands too; those are not confined to the worktree")
	start.Flags().BoolVar(&bgFlags.wait, "wait", false, "stay until the job is done")
	sub("list", "List the jobs, newest first", cobra.NoArgs, bgList)
	sub("show <id>", "Show a job and its changes", one, bgShow)
	sub("log <id>", "Print what a job did", one, bgLog)
	sub("stop <id>", "Stop a running job", one, bgStop)
	merge := sub("merge <id>", "Merge a finished job into the branch you are on", one, bgMerge)
	drop := sub("drop <id>", "Throw a job's changes away", one, bgDrop)
	for _, c := range []*cobra.Command{merge, drop} {
		c.Flags().BoolVarP(&bgFlags.yes, "yes", "y", false, "do not ask")
	}
	sub("work <id>", "Do the work of a job", one, func(_ *cobra.Command, args []string) error {
		j, err := bgFind(args[0])
		if err != nil {
			return err
		}
		return bgWork(j)
	}).Hidden = true
	rootCmd.AddCommand(bgCmd)
}

// bgSpawn starts "lt bg work" for a job and does not wait for it.
var bgSpawn = func(log *os.File, args []string) error {
	exe, err := ltProgram()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = log, log
	jobs.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

var bgKill = jobs.Kill

func bgStore() (*jobs.Store, error) {
	dir, err := userConfigDirFunc()
	if err != nil {
		return nil, err
	}
	return jobs.Open(filepath.Join(dir, "lt", "jobs")), nil
}

func bgFind(prefix string) (*jobs.Job, error) {
	store, err := bgStore()
	if err != nil {
		return nil, err
	}
	return store.Find(prefix)
}

func bgStart(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	task := strings.TrimSpace(strings.Join(args, " "))
	if task == "" || task == "-" {
		return errors.New("no task provided")
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if !gitInsideWorkTree(ctx, dir) {
		return errors.New("lt bg needs a git repository")
	}
	store, err := bgStore()
	if err != nil {
		return err
	}
	repo := repoTop(ctx, dir)
	dirty, err := worktree.Dirty(ctx, repo)
	if err != nil {
		return err
	}
	if dirty {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "The job starts from your last commit: your uncommitted changes are not part of it.")
	}
	parent, err := worktreeParent(repo)
	if err != nil {
		return err
	}
	id := jobs.NewID()
	tree, err := worktree.Create(ctx, repo, parent, id)
	if err != nil {
		return err
	}
	j := &jobs.Job{
		ID: id, Task: task, Repo: repo, Dir: tree.Dir, Branch: tree.Branch, Base: tree.Base,
		Check: bgFlags.check, AllowExec: bgFlags.allowExec, State: jobs.Running, Started: time.Now(),
	}
	undo := func(err error) error { return errors.Join(err, tree.Remove(ctx, true)) }
	if err := store.Save(j); err != nil {
		return undo(err)
	}
	out := cmd.OutOrStdout()
	if bgFlags.wait {
		_, _ = fmt.Fprintf(out, "Working on %s\n", id)
		if err := bgWork(j); err != nil {
			return err
		}
		bgWarn(out, j)
		_, _ = fmt.Fprintf(out, "Ready. Look at it with: lt bg show %s\n", id)
		return nil
	}

	log, err := os.OpenFile(store.LogPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		work := []string{"bg", "work", id}
		// The job talks to the model this command was told to use.
		cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
			if f.Changed {
				work = append(work, "--"+f.Name+"="+f.Value.String())
			}
		})
		err = bgSpawn(log, work)
		_ = log.Close()
	}
	if err != nil {
		j.State, j.Finished, j.Error = jobs.Dropped, time.Now(), "did not start: "+err.Error()
		_ = store.Save(j)
		return undo(fmt.Errorf("starting the job: %w", err))
	}
	_, _ = fmt.Fprintf(out, "Started %s\nFollow it with: lt bg show %s\n", id, id)
	return nil
}

// bgWork does a job in this process and records how it ended.
func bgWork(j *jobs.Job) (err error) {
	store, err := bgStore()
	if err != nil {
		return err
	}
	if j.State != jobs.Running || j.PID != 0 {
		return fmt.Errorf("job %s was started already", j.ID)
	}
	j.PID = os.Getpid()
	j.Process = jobs.Identity(j.PID)
	if err := store.Save(j); err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
		j.State, j.Finished = jobs.Ready, time.Now()
		if err != nil {
			j.State, j.Error = jobs.Failed, err.Error()
		}
		err = errors.Join(err, store.Save(j))
	}()

	log, err := os.OpenFile(store.LogPath(j.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	tree, err := bgTree(context.Background(), j)
	if err != nil {
		return err
	}
	back, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(j.Dir); err != nil {
		return err
	}
	defer func() { _ = os.Chdir(back) }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run := &ciRun{
		opts: ciOptions{write: true, allowExec: j.AllowExec, check: j.Check, retries: 2, timeout: bgTimeout, isolated: true},
		out:  log, log: log, changed: map[string]bool{},
	}
	result, runErr := run.runLimited(ctx, []string{j.Task})
	run.logf("\n%s\n", strings.TrimSpace(result))

	// Also what a failed run left is committed, so that it can be looked at.
	first, _, _ := strings.Cut(j.Task, "\n")
	_, _, err = tree.Commit(context.Background(), "lt: "+oneLine(first, 60))
	if err == nil {
		j.Files, err = tree.Files(context.Background())
	}
	if err == nil && len(j.Files) == 0 {
		err = errors.New("made no changes")
	}
	if runErr != nil {
		err = runErr
	}
	if err != nil {
		run.logf("failed: %v\n", err)
	}
	bgWarn(log, j)
	return err
}

// testFile matches the names test files go by in the usual languages.
var testFile = regexp.MustCompile(`(?i)(^|/)(tests?|specs?|__tests__|testdata)/|(^|/)(test_[^/]*|conftest\.py)$|[._-](test|tests|spec)\.[^/]+$|(Test|Tests|Spec)\.(java|kt|cs|swift|scala|php)$`)

// bgTests lists the changed files that decide how the job's own check ends:
// tests, and files the check names. A job can pass by changing those.
func bgTests(j *jobs.Job) (files []string) {
	if j.Check == "" {
		return nil
	}
	for _, f := range j.Files {
		if testFile.MatchString(f) || namesFile(filepath.ToSlash(j.Check), f) {
			files = append(files, f)
		}
	}
	return files
}

// namesFile reports whether command names file, and not only a longer name
// that ends in it: test_calc.py is not calc.py.
func namesFile(command, file string) bool {
	return regexp.MustCompile(`(^|[^\w.-])` + regexp.QuoteMeta(file) + `($|[^\w.-])`).MatchString(command)
}

func bgWarn(w io.Writer, j *jobs.Job) {
	if files := bgTests(j); len(files) > 0 {
		_, _ = fmt.Fprintf(w, "warning  the job changed the tests its check runs, so read these before you trust it: %s\n", strings.Join(files, ", "))
	}
}

func bgTree(ctx context.Context, j *jobs.Job) (*worktree.Tree, error) {
	return worktree.Open(ctx, j.Repo, filepath.Dir(j.Dir), filepath.Base(j.Dir))
}

func bgList(cmd *cobra.Command, _ []string) error {
	store, err := bgStore()
	if err != nil {
		return err
	}
	all, err := store.List()
	if len(all) == 0 {
		if err == nil {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), `No jobs. Start one with: lt bg start "task"`)
		}
		return err
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "id\tstate\ttime\tproject\ttask")
	for _, j := range all {
		state := string(j.State)
		if len(bgTests(j)) > 0 {
			state += ", tests changed"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", j.ID, state, bgTook(j), filepath.Base(j.Repo), oneLine(j.Task, 60))
	}
	return errors.Join(err, w.Flush())
}

// bgTook is how long a job ran, "-" when nobody knows.
func bgTook(j *jobs.Job) string {
	switch {
	case !j.Finished.IsZero():
		return j.Finished.Sub(j.Started).Round(time.Second).String()
	case j.State == jobs.Running:
		return time.Since(j.Started).Round(time.Second).String()
	}
	return "-"
}

func bgShow(cmd *cobra.Command, args []string) error {
	j, err := bgFind(args[0])
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	line := func(name, value string) {
		if value != "" {
			_, _ = fmt.Fprintf(out, "%-8s %s\n", name, value)
		}
	}
	line("job", j.ID)
	line("task", j.Task)
	line("state", string(j.State))
	line("error", j.Error)
	line("time", bgTook(j))
	line("check", j.Check)
	bgWarn(out, j)
	if _, err := os.Stat(j.Dir); err != nil {
		return nil // merged or dropped
	}
	line("folder", j.Dir)
	line("branch", j.Branch)
	if j.State == jobs.Running {
		_, _ = fmt.Fprintf(out, "\nWhat it is doing: lt bg log %s\n", j.ID)
		return nil
	}
	tree, err := bgTree(cmd.Context(), j)
	if err != nil {
		return err
	}
	diff, err := tree.Diff(cmd.Context())
	if err != nil {
		return err
	}
	if isTerminalOutput() {
		diff = shellrun.Visible(diff)
	}
	if diff = strings.TrimSpace(diff); diff != "" {
		_, _ = fmt.Fprintf(out, "\n%s\n", diff)
	}
	if j.State == jobs.Ready {
		_, _ = fmt.Fprintf(out, "\nTake it with: lt bg merge %s\n", j.ID)
	}
	return nil
}

func bgLog(cmd *cobra.Command, args []string) error {
	store, err := bgStore()
	if err != nil {
		return err
	}
	j, err := store.Find(args[0])
	if err != nil {
		return err
	}
	f, err := os.Open(store.LogPath(j.ID))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(cmd.OutOrStdout(), f)
	return err
}

func bgStop(cmd *cobra.Command, args []string) error {
	store, err := bgStore()
	if err != nil {
		return err
	}
	j, err := store.Find(args[0])
	if err != nil {
		return err
	}
	if j.State != jobs.Running {
		return fmt.Errorf("job %s is not running, it is %s", j.ID, j.State)
	}
	if j.PID == 0 {
		return fmt.Errorf("job %s is just starting, try again in a moment", j.ID)
	}
	if err := bgKill(j.PID); err != nil {
		return fmt.Errorf("stopping job %s: %w", j.ID, err)
	}
	// It may have finished in the meantime.
	if j, err = store.Find(j.ID); err != nil {
		return err
	}
	if j.State == jobs.Running || j.State == jobs.Lost {
		j.State, j.Finished, j.Error = jobs.Failed, time.Now(), "stopped"
		if err := store.Save(j); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Stopped %s. Its worktree is kept until: lt bg drop %s\n", j.ID, j.ID)
	return nil
}

// bgGit runs git in the user's checkout, without the programs that the
// repository's configuration names.
func bgGit(ctx context.Context, repo string, args ...string) (string, error) {
	name := args[0]
	if name == "merge" {
		filters, err := gitsafe.FilterArgs(ctx, repo)
		if err != nil {
			return "", fmt.Errorf("read the git filters: %w", err)
		}
		args = append(filters, args...)
	}
	out, err := gitsafe.Command(ctx, repo, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s: %w\n%s", name, err, text)
	}
	return text, nil
}

// bgConfirm asks before a job is merged or dropped.
func bgConfirm(cmd *cobra.Command, question string) (bool, error) {
	if bgFlags.yes {
		return true, nil
	}
	if stdinStatFunc() {
		return false, errors.New("nobody to ask: use --yes")
	}
	return shellrun.Confirm(question+" [y/N]: ", stdinForConfirm, cmd.ErrOrStderr())
}

func bgMerge(cmd *cobra.Command, args []string) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	store, err := bgStore()
	if err != nil {
		return err
	}
	j, err := store.Find(args[0])
	if err != nil {
		return err
	}
	if j.State != jobs.Ready {
		return fmt.Errorf("job %s cannot be merged, it is %s", j.ID, j.State)
	}
	tree, err := bgTree(ctx, j)
	if err != nil {
		return err
	}
	if _, err := tree.Files(ctx); err != nil { // also makes sure that git may run there
		return err
	}
	if dirty, err := worktree.Dirty(ctx, tree.Dir); err != nil {
		return err
	} else if dirty {
		return fmt.Errorf("%s has uncommitted changes, which the merge would lose: commit them there first", tree.Dir)
	}
	if dirty, err := worktree.Changed(ctx, j.Repo); err != nil {
		return err
	} else if dirty {
		return fmt.Errorf("%s has uncommitted changes: commit or stash them first", j.Repo)
	}
	into, err := bgGit(ctx, j.Repo, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("%s is on no branch: check one out first", j.Repo)
	}
	// What is shown is what gets merged, whatever happens to the branch.
	commit, err := bgGit(ctx, j.Repo, "rev-parse", "--verify", "refs/heads/"+j.Branch)
	if err != nil {
		return err
	}
	stat, err := bgGit(ctx, j.Repo, "diff", "--stat", "--no-ext-diff", tree.Base, commit)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s\n%s\n", oneLine(j.Task, 200), stat)
	bgWarn(out, j)
	if ok, err := bgConfirm(cmd, fmt.Sprintf("Merge this into %s of %s?", into, j.Repo)); err != nil || !ok {
		return err
	}
	if now, err := bgGit(ctx, j.Repo, "symbolic-ref", "--short", "HEAD"); err != nil || now != into {
		return fmt.Errorf("%s is no longer on %s: nothing was merged", j.Repo, into)
	}
	if _, err := bgGit(ctx, j.Repo, "merge", "--no-ff", "-m", "Merge "+j.Branch+": "+oneLine(j.Task, 60), commit); err != nil {
		if _, inMerge := bgGit(ctx, j.Repo, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); inMerge == nil {
			if _, aerr := bgGit(ctx, j.Repo, "merge", "--abort"); aerr != nil {
				return errors.Join(err, aerr)
			}
		}
		return fmt.Errorf("not merged, your folder is as it was and the job stays ready: %w", err)
	}
	j.State = jobs.Merged
	if err := store.Save(j); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Merged %s into %s.\n", j.ID, into)
	if err := tree.Remove(ctx, true); err != nil {
		return fmt.Errorf("merged, but the worktree could not be removed: %w", err)
	}
	return nil
}

func bgDrop(cmd *cobra.Command, args []string) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	store, err := bgStore()
	if err != nil {
		return err
	}
	j, err := store.Find(args[0])
	if err != nil {
		return err
	}
	if j.State == jobs.Running {
		return fmt.Errorf("job %s is running: lt bg stop %s", j.ID, j.ID)
	}
	if _, err := os.Stat(j.Dir); errors.Is(err, os.ErrNotExist) {
		if j.State == jobs.Merged || j.State == jobs.Dropped {
			return fmt.Errorf("job %s is %s already", j.ID, j.State)
		}
		j.State = jobs.Dropped
		_, _ = fmt.Fprintf(out, "The worktree of %s is gone already. If its branch is left: git branch -D %s\n", j.ID, j.Branch)
		return store.Save(j)
	}
	tree, err := bgTree(ctx, j)
	if err != nil {
		return err
	}
	if ok, err := bgConfirm(cmd, fmt.Sprintf("Delete %s and the branch %s (%s)?", j.Dir, j.Branch, oneLine(j.Task, 60))); err != nil || !ok {
		return err
	}
	if err := tree.Remove(ctx, true); err != nil {
		return err
	}
	if j.State != jobs.Merged {
		j.State = jobs.Dropped
	}
	_, _ = fmt.Fprintf(out, "Dropped %s.\n", j.ID)
	return store.Save(j)
}
