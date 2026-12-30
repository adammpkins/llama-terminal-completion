package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/githooks"
)

// resetGitHookFlags restores the git-hook flags after the test, because cobra
// keeps parsed flag values between Execute calls.
func resetGitHookFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { gitHookRun, gitHookBlocking, gitHookForce = "", false, false })
}

// gitHookCLI runs lt git-hook ... through the real root command and returns
// what it wrote to stdout plus its error.
func gitHookCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	gitHookRun, gitHookBlocking, gitHookForce = "", false, false
	var out strings.Builder
	rootCmd.SetOut(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil) })
	rootCmd.SetArgs(args)
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	err := rootCmd.Execute()
	return out.String(), err
}

// gitHookRepo gives the test an isolated config folder, moves into an empty
// folder and turns it into a fresh git repository.
func gitHookRepo(t *testing.T) {
	t.Helper()
	agentSandbox(t)
	resetGitHookFlags(t)
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

// gitHookHooksDir resolves the hooks directory of the current test repository.
func gitHookHooksDir(t *testing.T) string {
	t.Helper()
	dir, err := githooks.HooksDir(context.Background(), ".")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGitHooksCmdInstallWritesTheBlock(t *testing.T) {
	gitHookRepo(t)
	out, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", `ci --check "go test ./..."`)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	path := filepath.Join(gitHookHooksDir(t), "pre-commit")
	if !strings.Contains(out, path) || !strings.Contains(out, "lt git-hook remove pre-commit") {
		t.Errorf("output must name the file and how to remove it: %q", out)
	}
	if !strings.Contains(out, "every commit") || !strings.Contains(out, "take a while") {
		t.Errorf("output must warn about frequency and duration: %q", out)
	}
	if !strings.Contains(out, "does not stop the commit") {
		t.Errorf("output must say a failure does not block: %q", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `#!/bin/sh
# >>> lt >>>
# lt-hook: pre-commit
# lt-command: lt ci --check "go test ./..."
# lt-blocking: no
if command -v lt >/dev/null 2>&1 && [ -z "${LT_HOOK:-}" ]; then
    LT_HOOK=1 lt ci --check "go test ./..." || :
fi
# <<< lt <<<
`
	if string(data) != want {
		t.Errorf("hook file = %q, want %q", data, want)
	}
}

func TestGitHooksCmdInstallRequiresRun(t *testing.T) {
	gitHookRepo(t)
	out, err := gitHookCLI(t, "git-hook", "install", "pre-commit")
	if err == nil {
		t.Fatalf("install without --run succeeded: %s", out)
	}
	if !strings.Contains(err.Error(), "--run") || !strings.Contains(err.Error(), "ci --check") {
		t.Errorf("error must explain --run with an example: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(gitHookHooksDir(t), "pre-commit")); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("no hook file may be created")
	}
}

func TestGitHooksCmdRejectsForeignPrograms(t *testing.T) {
	gitHookRepo(t)
	for _, run := range []string{"/bin/sh -c echo hi", `C:\tools\evil.exe`, "lint.sh --fix"} {
		if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", run); err == nil || !strings.Contains(err.Error(), "program") {
			t.Errorf("--run %q: err = %v", run, err)
		}
	}
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "-m llama3.2 ask hi"); err == nil || !strings.Contains(err.Error(), "subcommand") {
		t.Errorf("--run starting with a flag: err = %v", err)
	}
	for _, run := range []string{"go test ./...", "lt ci hi"} {
		if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", run); err == nil || !strings.Contains(err.Error(), "no command") {
			t.Errorf("--run %q: err = %v", run, err)
		}
	}
	if _, statErr := os.Stat(filepath.Join(gitHookHooksDir(t), "pre-commit")); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("no hook file may be created")
	}
}

func TestGitHooksCmdPostCommitCannotBlock(t *testing.T) {
	gitHookRepo(t)
	_, err := gitHookCLI(t, "git-hook", "install", "post-commit", "--run", "ask hi", "--blocking")
	if err == nil || !strings.Contains(err.Error(), "post-commit cannot block") {
		t.Fatalf("err = %v", err)
	}
}

func TestGitHooksCmdBlockingInstallsTheExitCode(t *testing.T) {
	gitHookRepo(t)
	out, err := gitHookCLI(t, "git-hook", "install", "pre-push", "--run", "ci", "--blocking")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(out, "every push") || !strings.Contains(out, "stops the push") {
		t.Errorf("output = %q", out)
	}
	data, err := os.ReadFile(filepath.Join(gitHookHooksDir(t), "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	want := `#!/bin/sh
# >>> lt >>>
# lt-hook: pre-push
# lt-command: lt ci
# lt-blocking: yes
if command -v lt >/dev/null 2>&1 && [ -z "${LT_HOOK:-}" ]; then
    LT_HOOK=1 lt ci </dev/null
    status=$?
    if [ "$status" -ne 0 ]; then
        exit "$status"
    fi
elif [ -z "${LT_HOOK:-}" ]; then
    echo "lt is not on the PATH: the pre-push check did not run" >&2
fi
# <<< lt <<<
`
	if string(data) != want {
		t.Errorf("hook file = %q, want %q", data, want)
	}
	list, err := gitHookCLI(t, "git-hook", "list")
	if err != nil || !strings.Contains(list, "pre-push  blocking  lt ci") {
		t.Errorf("list = %q, %v", list, err)
	}
}

func TestGitHooksCmdListShowsEveryHook(t *testing.T) {
	gitHookRepo(t)
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-push", "--run", "ci", "--blocking"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", `ask "hi"`); err != nil {
		t.Fatal(err)
	}
	out, err := gitHookCLI(t, "git-hook", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 || lines[0] != `pre-commit  non-blocking  lt ask "hi"` || lines[1] != "pre-push  blocking  lt ci" {
		t.Errorf("list = %q", out)
	}
}

func TestGitHooksCmdListEmpty(t *testing.T) {
	gitHookRepo(t)
	out, err := gitHookCLI(t, "git-hook", "list")
	if err != nil || !strings.Contains(out, "No lt git hooks installed") {
		t.Fatalf("list = %q, %v", out, err)
	}
}

func TestGitHooksCmdReinstallReplacesTheBlock(t *testing.T) {
	gitHookRepo(t)
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask one"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask two", "--blocking"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(gitHookHooksDir(t), "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if strings.Count(s, "# >>> lt >>>") != 1 || !strings.Contains(s, "# lt-command: lt ask two") || strings.Contains(s, "ask one") {
		t.Errorf("hook file = %q", s)
	}
}

func TestGitHooksCmdRemoveKeepsTheRest(t *testing.T) {
	gitHookRepo(t)
	if _, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask hi"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(gitHookHooksDir(t), "pre-commit")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\necho done\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := gitHookCLI(t, "git-hook", "remove", "pre-commit")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !strings.Contains(out, "kept") {
		t.Errorf("output = %q", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "echo done") || strings.Contains(string(data), "# >>> lt >>>") {
		t.Errorf("hook file = %q", data)
	}
	out, err = gitHookCLI(t, "git-hook", "remove", "pre-commit")
	if err != nil || !strings.Contains(out, "nothing to remove") {
		t.Errorf("second remove = %q, %v", out, err)
	}
}

func TestGitHooksCmdRemoveDeletesTheFile(t *testing.T) {
	gitHookRepo(t)
	if _, err := gitHookCLI(t, "git-hook", "install", "post-commit", "--run", "ask hi"); err != nil {
		t.Fatal(err)
	}
	out, err := gitHookCLI(t, "git-hook", "remove", "post-commit")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	path := filepath.Join(gitHookHooksDir(t), "post-commit")
	if !strings.Contains(out, "deleted") {
		t.Errorf("output = %q", out)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("hook file must be gone: %v", statErr)
	}
}

func TestGitHooksCmdOutsideRepoNeedsForce(t *testing.T) {
	gitHookRepo(t)
	outside := t.TempDir()
	if out, err := exec.Command("git", "config", "core.hooksPath", outside).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v\n%s", err, out)
	}
	_, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask hi")
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("install without --force: err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "pre-commit")); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("nothing may be written outside the repository")
	}
	out, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask hi", "--force")
	if err != nil {
		t.Fatalf("install with --force: %v", err)
	}
	if !strings.Contains(out, filepath.Join(outside, "pre-commit")) {
		t.Errorf("output = %q", out)
	}
	data, err := os.ReadFile(filepath.Join(outside, "pre-commit"))
	if err != nil || !strings.Contains(string(data), "# lt-command: lt ask hi") {
		t.Errorf("hook file = %q, %v", data, err)
	}
	list, err := gitHookCLI(t, "git-hook", "list")
	if err != nil || !strings.Contains(list, "pre-commit  non-blocking  lt ask hi") {
		t.Errorf("list = %q, %v", list, err)
	}
}

func TestGitHooksCmdNotAGitRepo(t *testing.T) {
	agentSandbox(t) // isolated config and an empty folder, but no git init
	resetGitHookFlags(t)
	_, err := gitHookCLI(t, "git-hook", "install", "pre-commit", "--run", "ask hi")
	if err == nil || !strings.Contains(err.Error(), "find hooks dir") {
		t.Fatalf("err = %v", err)
	}
}

func TestGitHooksCmdUnknownHook(t *testing.T) {
	gitHookRepo(t)
	for _, args := range [][]string{
		{"git-hook", "install", "post-checkout", "--run", "ask hi"},
		{"git-hook", "remove", "post-checkout"},
	} {
		if _, err := gitHookCLI(t, args...); err == nil || !strings.Contains(err.Error(), "unknown hook") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}
