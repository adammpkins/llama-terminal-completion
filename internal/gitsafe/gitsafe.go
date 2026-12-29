// Package gitsafe runs git for lt's own bookkeeping in repositories nobody
// vouched for. The configuration inside a .git folder can name programs that
// git then runs; an unpacked archive can bring such a folder along. None of
// them may run, because lt calls git without asking the user first.
package gitsafe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Command returns a git command for dir that runs no hooks, no file system
// monitor and no downloads of missing objects. Filters (clean, smudge) still
// run; see FilterArgs for commands that read or write file contents.
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	full := append([]string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "protocol.allow=never",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	return cmd
}

// lfsHarmless matches the settings that Git LFS itself leaves in a repository.
var lfsHarmless = regexp.MustCompile(`^lfs\.(repositoryformatversion|(.*\.)?(access|locksverify))$`)

// FilterArgs returns the options that switch off every filter the repository
// itself configures. Filters from the user's own configuration, such as Git
// LFS, are kept. Git LFS is a special case: it takes programs to run (its
// extensions, transfer agents and the login helpers) from the repository's
// configuration too, so it is switched off when there is any such setting.
// FilterArgs returns nil when there is nothing to switch off.
func FilterArgs(ctx context.Context, dir string) ([]string, error) {
	out, err := Command(ctx, dir, "config", "--show-scope", "--includes", "--null", "--name-only",
		"--get-regexp", `^(filter|lfs|credential)\.|^core\.(sshcommand|askpass|gitproxy)$`).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return nil, nil // no such setting
		}
		return nil, err
	}
	var args []string
	seen := map[string]bool{}
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		scope, key := fields[i], fields[i+1]
		dot := strings.LastIndex(key, ".")
		if scope == "global" || scope == "system" || scope == "command" || lfsHarmless.MatchString(key) {
			continue
		}
		name := "filter.lfs"
		if strings.HasPrefix(key, "filter.") {
			if dot < len("filter.") {
				continue
			}
			name = key[:dot]
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		args = append(args, "-c", name+".clean=", "-c", name+".smudge=", "-c", name+".process=", "-c", name+".required=false")
	}
	return args, nil
}

// OwnWorkTree reports whether the working tree git uses for dir is the folder
// that holds the nearest .git. A repository can point core.worktree at any
// other folder, such as the user's home. GIT_DIR and GIT_WORK_TREE are the
// user's own choice and are believed.
func OwnWorkTree(ctx context.Context, dir string) bool {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" {
		return true
	}
	out, err := Command(ctx, dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return false
	}
	top, err := os.Stat(strings.TrimRight(string(out), "\r\n"))
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	for {
		if _, err := os.Lstat(filepath.Join(abs, ".git")); err == nil {
			own, err := os.Stat(abs)
			return err == nil && os.SameFile(own, top)
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return false
		}
		abs = parent
	}
}
