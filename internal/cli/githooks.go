package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/githooks"
	"github.com/spf13/cobra"
)

// ---------------------------------------------------------------------------
// lt git-hook command
// ---------------------------------------------------------------------------

var (
	gitHookRun      string
	gitHookBlocking bool
	gitHookForce    bool
)

var gitHookCmd = &cobra.Command{
	Use:   "git-hook",
	Short: "Manage lt blocks in this repository's git hooks",
	Long: `Install, list and remove lt blocks in this repository's git hooks.

A block runs one lt command from a hook (pre-commit, post-commit or
pre-push) without touching what else the hook does. The stored command is
"lt <arguments>", so --run holds only the arguments, starting with the
subcommand.`,
}

var gitHookInstallCmd = &cobra.Command{
	Use:   "install <pre-commit|post-commit|pre-push>",
	Short: "Install an lt block in one git hook",
	Long: `Install an lt block in one of this repository's git hooks.

--run is required and has no default: it holds the lt arguments the hook
executes, starting with the subcommand. What to check depends on your
project, so lt will not guess.

Examples:
  lt git-hook install pre-commit --run 'ci --check "go test ./..." --write "Fix the failing tests"'
  lt git-hook install pre-push --run 'ci --check "go vet ./..." "Look for leftover debug output"' --blocking`,
	Args: cobra.ExactArgs(1),
	RunE: runGitHookInstall,
}

var gitHookListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the lt blocks in this repository's git hooks",
	Args:  cobra.NoArgs,
	RunE:  runGitHookList,
}

var gitHookRemoveCmd = &cobra.Command{
	Use:   "remove <pre-commit|post-commit|pre-push>",
	Short: "Remove the lt block from one git hook",
	Args:  cobra.ExactArgs(1),
	RunE:  runGitHookRemove,
}

func init() {
	gitHookInstallCmd.Flags().StringVar(&gitHookRun, "run", "", `lt arguments to run, starting with the subcommand, e.g. 'ci --check "go test ./..."'`)
	gitHookInstallCmd.Flags().BoolVar(&gitHookBlocking, "blocking", false, "stop the commit or push when the lt command fails (pre-commit and pre-push only)")
	gitHookInstallCmd.Flags().BoolVar(&gitHookForce, "force", false, "install even when the hooks folder belongs to other repositories")
	gitHookCmd.AddCommand(gitHookInstallCmd, gitHookListCmd, gitHookRemoveCmd)
	rootCmd.AddCommand(gitHookCmd)
}

// isGitHookName reports whether hook is one of the hooks lt manages.
func isGitHookName(hook string) bool {
	switch hook {
	case "pre-commit", "post-commit", "pre-push":
		return true
	}
	return false
}

// checkRunArg rejects --run values that do not start with an lt subcommand:
// the hook executes "lt <arguments>", so a program path or file would never
// reach lt.
func checkRunArg(run string) error {
	first := strings.Fields(run)[0]
	switch {
	case strings.HasPrefix(first, "-"):
		return errors.New(`--run must start with the lt subcommand, not a flag, e.g. 'ci --check "go test ./..."'`)
	case strings.ContainsAny(first, `/\`) || strings.Contains(first, "."):
		return fmt.Errorf(`--run %q starts with a program, not an lt subcommand: the hook runs "lt <arguments>"`, run)
	}
	for _, c := range rootCmd.Commands() {
		if c.Name() == first || c.HasAlias(first) {
			return nil
		}
	}
	return fmt.Errorf(`--run %q: lt has no command %q; the hook runs "lt <arguments>"`, run, first)
}

// gitHookEnv is the environment git children run with: the process
// environment minus GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE and
// GIT_COMMON_DIR, so the directory passed to the command alone decides
// which repository is used.
func gitHookEnv() []string {
	ignore := map[string]bool{
		"GIT_DIR":        true,
		"GIT_WORK_TREE":  true,
		"GIT_INDEX_FILE": true,
		"GIT_COMMON_DIR": true,
	}
	env := os.Environ()
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if !ignore[name] {
			kept = append(kept, kv)
		}
	}
	return kept
}

// gitHookRunGit runs git in dir and returns its stdout. It is a variable so
// a test can substitute it; the git-hook tests use the real git in a
// temporary repository instead.
var gitHookRunGit = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitHookEnv()
	return cmd.Output()
}

// gitHookRevParse runs `git rev-parse arg` in dir and returns the trimmed
// result as an absolute path.
func gitHookRevParse(ctx context.Context, dir, arg string) (string, error) {
	out, err := gitHookRunGit(ctx, dir, "rev-parse", arg)
	if err != nil {
		return "", fmt.Errorf("resolve repository in %s: %w", dir, err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", fmt.Errorf("resolve repository in %s: git returned an empty path", dir)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return p, nil
}

// gitHookOutsideRepo reports whether hooksDir is neither inside the working
// tree nor inside the common git directory of the repository at cwd. Such a
// directory (usually a global core.hooksPath) is shared by other
// repositories, so installing there affects them too.
func gitHookOutsideRepo(ctx context.Context, cwd, hooksDir string) (bool, error) {
	top, err := gitHookRevParse(ctx, cwd, "--show-toplevel")
	if err != nil {
		return false, err
	}
	common, err := gitHookRevParse(ctx, cwd, "--git-common-dir")
	if err != nil {
		return false, err
	}
	return !gitHookInside(hooksDir, top) && !gitHookInside(hooksDir, common), nil
}

// gitHookRealPath resolves links in the part of the path that exists, because
// git resolves them in some of its answers and not in others.
func gitHookRealPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(gitHookRealPath(parent), filepath.Base(p))
}

// gitHookInside reports whether target equals base or sits below it.
func gitHookInside(target, base string) bool {
	target, base = gitHookRealPath(target), gitHookRealPath(base)
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// gitHookWarn tells the user when the hook fires and that the lt command
// may take a while.
func gitHookWarn(w io.Writer, hook string) {
	switch hook {
	case "post-commit":
		_, _ = fmt.Fprintln(w, "Warning: the hook runs after every commit; the lt command may take a while, and the commit waits for it.")
	case "pre-push":
		_, _ = fmt.Fprintln(w, "Warning: the hook runs on every push; the lt command may take a while, and the push waits for it.")
	default:
		_, _ = fmt.Fprintln(w, "Warning: the hook runs on every commit; the lt command may take a while, and the commit waits for it.")
	}
}

// gitHookStopWord is the noun the hook can stop: commits, or pushes for
// pre-push.
func gitHookStopWord(hook string) string {
	if hook == "pre-push" {
		return "push"
	}
	return "commit"
}

// runGitHookInstall writes the lt block into the named hook of the
// repository at the current directory.
func runGitHookInstall(cmd *cobra.Command, args []string) error {
	hook := args[0]
	if !isGitHookName(hook) {
		return fmt.Errorf("unknown hook %q: want pre-commit, post-commit or pre-push", hook)
	}
	run := strings.TrimSpace(gitHookRun)
	if run == "" {
		return errors.New(`--run is required: it holds the lt arguments the hook executes, e.g. --run 'ci --check "go test ./..." --write "Fix the failing tests"'`)
	}
	if err := checkRunArg(run); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot determine working directory: %w", err)
	}
	ctx := context.Background()
	dir, err := githooks.HooksDir(ctx, cwd)
	if err != nil {
		return err
	}
	outside, err := gitHookOutsideRepo(ctx, cwd, dir)
	if err != nil {
		return err
	}
	if outside && !gitHookForce {
		return fmt.Errorf("the hooks folder %s is outside this repository (core.hooksPath?): installing there affects every repository that shares it; re-run with --force to confirm", dir)
	}
	action := githooks.Action{Hook: hook, Command: "lt " + run, Blocking: gitHookBlocking}
	if err := githooks.Install(dir, action); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(w, "Installed %s in %s\n", hook, filepath.Join(dir, hook))
	gitHookWarn(w, hook)
	noun := gitHookStopWord(hook)
	if gitHookBlocking {
		_, _ = fmt.Fprintf(w, "A non-zero exit from the lt command stops the %s.\n", noun)
	} else {
		_, _ = fmt.Fprintf(w, "A non-zero exit from the lt command does not stop the %s.\n", noun)
	}
	_, _ = fmt.Fprintf(w, "Remove it later with: lt git-hook remove %s\n", hook)
	return nil
}

// runGitHookList prints every lt block found in the repository's hooks.
func runGitHookList(cmd *cobra.Command, _ []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot determine working directory: %w", err)
	}
	dir, err := githooks.HooksDir(context.Background(), cwd)
	if err != nil {
		return err
	}
	actions, err := githooks.List(dir)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if len(actions) == 0 {
		_, _ = fmt.Fprintln(w, `No lt git hooks installed. Install one with: lt git-hook install <hook> --run "<lt arguments>"`)
		return nil
	}
	for _, a := range actions {
		mode := "non-blocking"
		if a.Blocking {
			mode = "blocking"
		}
		_, _ = fmt.Fprintf(w, "%s  %s  %s\n", a.Hook, mode, a.Command)
	}
	return nil
}

// runGitHookRemove deletes the lt block from the named hook.
func runGitHookRemove(cmd *cobra.Command, args []string) error {
	hook := args[0]
	if !isGitHookName(hook) {
		return fmt.Errorf("unknown hook %q: want pre-commit, post-commit or pre-push", hook)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot determine working directory: %w", err)
	}
	dir, err := githooks.HooksDir(context.Background(), cwd)
	if err != nil {
		return err
	}
	removed, err := githooks.Remove(dir, hook)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, hook)
	w := cmd.OutOrStdout()
	if !removed {
		_, _ = fmt.Fprintf(w, "No lt block in %s: nothing to remove.\n", path)
		return nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		_, _ = fmt.Fprintf(w, "Removed the %s hook and deleted %s\n", hook, path)
	} else {
		_, _ = fmt.Fprintf(w, "Removed the lt block from %s; the rest of the hook was kept\n", path)
	}
	return nil
}
