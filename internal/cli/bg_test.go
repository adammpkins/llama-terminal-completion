package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/adammpkins/llama-terminal-completion/internal/jobs"
)

// bgSandbox is a repository with one commit, and a scripted model.
func bgSandbox(t *testing.T, responses ...string) (configDir string) {
	t.Helper()
	_, configDir = agentSandbox(t, responses...)
	swarmRepo(t)
	cache := t.TempDir()
	userCacheDirFunc = func() (string, error) { return cache, nil }
	spawn, kill := bgSpawn, bgKill
	bgSpawn = func(*os.File, []string) error { t.Error("a process was started"); return nil }
	bgKill = func(int) error { t.Error("a process was killed"); return nil }
	reset := func() { bgFlags.check, bgFlags.allowExec, bgFlags.wait, bgFlags.yes = "", false, false, false }
	reset()
	t.Cleanup(func() { userCacheDirFunc = os.UserCacheDir; bgSpawn, bgKill = spawn, kill; reset() })
	return configDir
}

func bg(run func(*cobra.Command, []string) error, args ...string) (string, error) {
	var out strings.Builder
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := run(cmd, args)
	return out.String(), err
}

func writes(path, content string) string {
	return toolCall("write_file", `{"path":"`+path+`","content":"`+content+`"}`)
}

func onlyJob(t *testing.T) *jobs.Job {
	t.Helper()
	store, err := bgStore()
	if err != nil {
		t.Fatal(err)
	}
	all, err := store.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("jobs = %v, %v", all, err)
	}
	return all[0]
}

func fileIs(t *testing.T, path, want string) {
	t.Helper()
	got, _ := os.ReadFile(path)
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}

func TestBackgroundStartShowMerge(t *testing.T) {
	bgSandbox(t, writes("sum.txt", `one\nJOB\nthree\n`), answer("ALL-DONE"))
	put(t, "mine.txt", "not committed\n")
	bgFlags.wait, bgFlags.check = true, "git --version"
	out, err := bg(bgStart, "change it\nwith care")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "uncommitted changes are not part of it") {
		t.Errorf("out = %s", out)
	}
	j := onlyJob(t)
	if j.State != jobs.Ready || len(j.Files) != 1 || j.Files[0] != "sum.txt" || j.Finished.IsZero() {
		t.Errorf("job = %+v", j)
	}
	fileIs(t, "sum.txt", "one\ntwo\nthree\n")
	fileIs(t, "mine.txt", "not committed\n")
	if got := git(t, "log", "-1", "--format=%s", j.Branch); got != "lt: change it" {
		t.Errorf("commit message = %q", got)
	}
	if refs := git(t, "for-each-ref", "refs/lt"); refs != "" {
		t.Errorf("the job left checkpoints in the user's repository: %s", refs)
	}
	if out, err := bg(bgShow, j.ID[:len(j.ID)-1]); err != nil || !strings.Contains(out, "+JOB") || !strings.Contains(out, "ready") {
		t.Errorf("show = %s, %v", out, err)
	}
	if out, err := bg(bgLog, j.ID); err != nil || !strings.Contains(out, "write_file") || !strings.Contains(out, "ALL-DONE") {
		t.Errorf("log = %s, %v", out, err)
	}
	if out, err := bg(bgList); err != nil || !strings.Contains(out, j.ID+"  ready") || !strings.Contains(out, "change it with care") {
		t.Errorf("list = %s, %v", out, err)
	}

	bgFlags.yes = true
	if err := os.Remove("mine.txt"); err != nil {
		t.Fatal(err)
	}
	put(t, "sum.txt", "MINE\n")
	if _, err := bg(bgMerge, j.ID); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("merge into a changed folder: %v", err)
	}
	fileIs(t, "sum.txt", "MINE\n")
	git(t, "checkout", "-q", "--", "sum.txt")
	if out, err := bg(bgMerge, j.ID); err != nil || !strings.Contains(out, "sum.txt") {
		t.Fatalf("merge = %s, %v", out, err)
	}
	fileIs(t, "sum.txt", "one\nJOB\nthree\n")
	if n := len(strings.Fields(git(t, "log", "-1", "--format=%P"))); n != 2 {
		t.Errorf("the merge commit has %d parents", n)
	}
	noTreesLeft(t)
	if j := onlyJob(t); j.State != jobs.Merged {
		t.Errorf("state = %s", j.State)
	}
	for name, run := range map[string]func(*cobra.Command, []string) error{"merge": bgMerge, "drop": bgDrop, "stop": bgStop} {
		if _, err := bg(run, j.ID); err == nil {
			t.Errorf("%s of a merged job works", name)
		}
	}
}

func TestBackgroundConflictLeavesEverythingAsItWas(t *testing.T) {
	bgSandbox(t, writes("sum.txt", `one\nJOB\nthree\n`), answer("done"))
	bgFlags.wait, bgFlags.yes = true, true
	if _, err := bg(bgStart, "task"); err != nil {
		t.Fatal(err)
	}
	put(t, "sum.txt", "one\nUSER\nthree\n")
	git(t, "commit", "-qam", "user")
	head := git(t, "rev-parse", "HEAD")
	j := onlyJob(t)
	if _, err := bg(bgMerge, j.ID); err == nil || !strings.Contains(err.Error(), "stays ready") {
		t.Fatalf("err = %v", err)
	}
	fileIs(t, "sum.txt", "one\nUSER\nthree\n")
	if s := git(t, "status", "--porcelain"); s != "" || git(t, "rev-parse", "HEAD") != head {
		t.Errorf("status = %q", s)
	}
	if j := onlyJob(t); j.State != jobs.Ready {
		t.Errorf("state = %s", j.State)
	}
	if _, err := bg(bgDrop, j.ID); err != nil {
		t.Fatal(err)
	}
	noTreesLeft(t)
	if j := onlyJob(t); j.State != jobs.Dropped {
		t.Errorf("state = %s", j.State)
	}
}

func TestBackgroundAsksBeforeMergeAndDrop(t *testing.T) {
	bgSandbox(t, writes("sum.txt", "x"), answer("done"))
	bgFlags.wait = true
	if _, err := bg(bgStart, "task"); err != nil {
		t.Fatal(err)
	}
	stdin := stdinStatFunc
	defer func() { stdinStatFunc, stdinForConfirm = stdin, nil }()
	id := onlyJob(t).ID
	for _, run := range []func(*cobra.Command, []string) error{bgMerge, bgDrop} {
		stdinStatFunc = func() bool { return true }
		if _, err := bg(run, id); err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("without a terminal: %v", err)
		}
		stdinStatFunc = func() bool { return false }
		stdinForConfirm = strings.NewReader("n\n")
		if _, err := bg(run, id); err != nil {
			t.Error(err)
		}
	}
	if j := onlyJob(t); j.State != jobs.Ready {
		t.Errorf("state after two times no = %s", j.State)
	}
	fileIs(t, "sum.txt", "one\ntwo\nthree\n")
}

func TestBackgroundFailedRunsKeepTheirWork(t *testing.T) {
	bgSandbox(t, writes("sum.txt", "half"), answer("1"), answer("2"), answer("3"))
	bgFlags.wait, bgFlags.check, bgFlags.yes = true, "git no-such-command", true
	if _, err := bg(bgStart, "task"); err == nil {
		t.Fatal("a failing check is no error")
	}
	j := onlyJob(t)
	if j.State != jobs.Failed || !strings.Contains(j.Error, "check") || len(j.Files) != 1 {
		t.Errorf("job = %+v", j)
	}
	if got := git(t, "show", j.Branch+":sum.txt"); got != "half" {
		t.Errorf("the branch holds %q", got)
	}
	if _, err := bg(bgMerge, j.ID); err == nil {
		t.Error("a failed job was merged")
	}
}

func TestBackgroundNoChangesIsAFailure(t *testing.T) {
	bgSandbox(t, answer("I would change it"))
	bgFlags.wait = true
	if _, err := bg(bgStart, "task"); err == nil {
		t.Error("no error")
	}
	if j := onlyJob(t); j.State != jobs.Failed || j.Error != "made no changes" {
		t.Errorf("job = %+v", j)
	}
}

func TestBackgroundDetached(t *testing.T) {
	bgSandbox(t)
	var args []string
	bgSpawn = func(_ *os.File, a []string) error { args = a; return nil }
	out, err := bg(bgStart, "task")
	if err != nil {
		t.Fatal(err)
	}
	j := onlyJob(t)
	if strings.Join(args, " ") != "bg work "+j.ID || !strings.Contains(out, "Started "+j.ID) || j.State != jobs.Running {
		t.Errorf("args = %v, out = %s, job = %+v", args, out, j)
	}
	for _, run := range []func(*cobra.Command, []string) error{bgStop, bgMerge, bgDrop} {
		if _, err := bg(run, j.ID); err == nil {
			t.Error("a starting job was stopped, merged or dropped")
		}
	}

	store, _ := bgStore()
	j.PID = os.Getpid()
	j.Process = jobs.Identity(j.PID)
	if err := store.Save(j); err != nil {
		t.Fatal(err)
	}
	if err := bgWork(j); err == nil {
		t.Error("the same job was started twice")
	}
	killed := 0
	bgKill = func(pid int) error { killed = pid; return nil }
	if _, err := bg(bgStop, j.ID); err != nil || killed != j.PID {
		t.Errorf("stop: %v, killed %d", err, killed)
	}
	if j := onlyJob(t); j.State != jobs.Failed || j.Error != "stopped" {
		t.Errorf("job = %+v", j)
	}
}

func TestBackgroundStartFailureLeavesNothing(t *testing.T) {
	bgSandbox(t)
	bgSpawn = func(*os.File, []string) error { return errors.New("no more processes") }
	if _, err := bg(bgStart, "task"); err == nil || !strings.Contains(err.Error(), "no more processes") {
		t.Errorf("err = %v", err)
	}
	noTreesLeft(t)
	if j := onlyJob(t); j.State != jobs.Dropped {
		t.Errorf("state = %s", j.State)
	}
}

func TestBackgroundNeedsARepository(t *testing.T) {
	bgSandbox(t)
	t.Chdir(t.TempDir())
	if _, err := bg(bgStart, "task"); err == nil || !strings.Contains(err.Error(), "git repository") {
		t.Errorf("err = %v", err)
	}
}

func TestBackgroundLeavesNoNotes(t *testing.T) {
	configDir := bgSandbox(t, toolCall("remember", `{"kind":"fact","text":"SECRET-NOTE"}`), writes("sum.txt", "x"), answer("done"))
	bgFlags.wait, bgFlags.allowExec = true, true
	if _, err := bg(bgStart, "task"); err != nil {
		t.Fatal(err)
	}
	_ = filepath.WalkDir(configDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(path, "memory") {
			t.Errorf("the job wrote %s", path)
		}
		return nil
	})
}
