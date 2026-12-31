// Package gitsafe runs git for lt's own bookkeeping in repositories nobody
// vouched for. The configuration inside a .git folder can name programs that
// git then runs; an unpacked archive can bring such a folder along. None of
// them may run, because lt calls git without asking the user first.
package gitsafe

import (
	"context"
	"errors"
	"io/fs"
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

// OwnHistory reports whether the history that git shows for dir belongs to it. A
// .git that is a file, or that has links or a commondir in it, can lead into any
// other repository of the user. Work trees and submodules made by git are
// believed, because the place that they lead to names them too.
func OwnHistory(ctx context.Context, dir string) bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	top, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	at := filepath.Join(top, ".git")
	info, err := os.Lstat(at)
	for err != nil {
		up := filepath.Dir(top)
		if up == top {
			return false
		}
		top, at = up, filepath.Join(up, ".git")
		info, err = os.Lstat(at)
	}
	if info.IsDir() {
		return plainStore(at)
	}
	if !info.Mode().IsRegular() {
		return false
	}
	store, ok := pointer(at, top, "gitdir:")
	if !ok {
		return false
	}
	if _, err := os.Lstat(filepath.Join(store, "commondir")); err == nil { // a work tree
		common, ok := pointer(filepath.Join(store, "commondir"), store, "")
		back, named := pointer(filepath.Join(store, "gitdir"), store, "")
		return ok && named && same(back, at) && same(common, filepath.Dir(filepath.Dir(store))) &&
			filepath.Base(filepath.Dir(store)) == "worktrees" && plainStore(common)
	}
	out, err := Command(ctx, dir, "config", "--file", filepath.Join(store, "config"), "--get", "core.worktree").Output()
	if err != nil {
		return false
	}
	tree := strings.TrimSpace(string(out))
	if !filepath.IsAbs(tree) {
		tree = filepath.Join(store, tree)
	}
	return same(tree, top) && plainStore(store)
}

// plainStore reports whether nothing in a .git folder leads out of it.
func plainStore(store string) bool {
	return filepath.WalkDir(store, func(at string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(store, at)
		if err != nil {
			return err
		}
		// On Windows a junction is irregular and no link.
		if e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || strings.EqualFold(rel, "commondir") {
			return errors.New("leads out")
		}
		// Many files, and git shows none of them without a name from the rest.
		// SkipDir for a file would skip everything beside it.
		if e.IsDir() && (rel == "objects" || rel == "modules") {
			return fs.SkipDir
		}
		return nil
	}) == nil
}

// pointer reads a path that git keeps in a file, relative to from.
func pointer(file, from, prefix string) (string, bool) {
	b, err := os.ReadFile(file)
	text, ok := strings.CutPrefix(string(b), prefix)
	text = strings.TrimSpace(text)
	if err != nil || !ok || text == "" {
		return "", false
	}
	if !filepath.IsAbs(text) {
		text = filepath.Join(from, text)
	}
	return filepath.Clean(text), true
}

func same(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
