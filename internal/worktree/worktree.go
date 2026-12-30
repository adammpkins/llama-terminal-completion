// Package worktree gives an agent its own copy of a repository in a git
// linked worktree, so parallel or unattended runs never touch the user's
// checkout. A tree is a folder <parent>/<name> checked out on branch
// lt/<name>, created from the repository's HEAD.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
)

// namePattern is the only accepted worktree name: it is also used as a
// branch suffix, so it must be safe on every platform.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,60}$`)

// fallbackName and fallbackEmail are the identity commits use when the
// repository's configuration sets neither.
const (
	fallbackName  = "LlamaTerm"
	fallbackEmail = "lt@localhost"
)

// Tree describes one agent worktree. Base is the commit the tree was
// created from; Diff and Files measure changes against it.
type Tree struct {
	Name   string // validated name
	Dir    string // folder holding the checkout, <parent>/<name>
	Branch string // branch checked out in Dir, lt/<name>
	Base   string // commit the tree started from
	Repo   string // repository the tree belongs to
}

// readsFiles are the git commands that read or write the files of a working
// tree, and would run the filters the repository configures.
var readsFiles = map[string]bool{"add": true, "commit": true, "status": true, "worktree": true}

// gitRun runs git in dir with explicit arguments (no shell) and returns its
// stdout. On non-zero exit the error carries git's stderr. No program that
// the repository's configuration names is run. Tests replace it.
var gitRun = func(ctx context.Context, dir string, args ...string) (string, error) {
	full := args
	if slices.ContainsFunc(args, func(a string) bool { return readsFiles[a] }) {
		filters, err := gitsafe.FilterArgs(ctx, dir)
		if err != nil {
			return "", fmt.Errorf("read the git filters: %w", err)
		}
		full = append(filters, args...)
	}
	cmd := gitsafe.Command(ctx, dir, full...)
	cmd.Env = append(gitEnv(), "GIT_NO_LAZY_FETCH=1")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), detail)
	}
	return stdout.String(), nil
}

// gitOut runs git in dir and returns trimmed stdout.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitRun(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// gitEnv returns the environment git children run with: the process
// environment minus the variables a git hook sets to point at its own
// repository, plus GIT_TERMINAL_PROMPT=0, so a lookup resolves the repository at the given
// directory alone and git never asks for credentials.
func gitEnv() []string {
	ignore := map[string]bool{
		"GIT_DIR":        true,
		"GIT_WORK_TREE":  true,
		"GIT_INDEX_FILE": true,
		"GIT_COMMON_DIR": true,
	}
	env := os.Environ()
	kept := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if !ignore[name] {
			kept = append(kept, kv)
		}
	}
	return append(kept, "GIT_TERMINAL_PROMPT=0")
}

// validName reports whether name may be used for a worktree.
func validName(name string) bool {
	return namePattern.MatchString(name)
}

// headCommit returns the full hash of the repository's HEAD.
func headCommit(ctx context.Context, repo string) (string, error) {
	return gitOut(ctx, repo, "rev-parse", "HEAD")
}

// isWorkTree reports whether repo is inside a git work tree.
func isWorkTree(ctx context.Context, repo string) bool {
	out, err := gitOut(ctx, repo, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// worktreeEntry is one row of `git worktree list --porcelain`.
type worktreeEntry struct {
	path   string
	branch string // full ref such as refs/heads/lt/name; empty when detached
}

// worktreeList returns every registered worktree of repo, main first.
func worktreeList(ctx context.Context, repo string) ([]worktreeEntry, error) {
	out, err := gitOut(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var entries []worktreeEntry
	var cur *worktreeEntry
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "worktree "):
			if cur != nil {
				entries = append(entries, *cur)
			}
			cur = &worktreeEntry{path: strings.TrimSpace(line[len("worktree "):])}
		case strings.HasPrefix(line, "branch ") && cur != nil:
			cur.branch = strings.TrimSpace(line[len("branch "):])
		}
	}
	if cur != nil {
		entries = append(entries, *cur)
	}
	return entries, nil
}

// samePath reports whether a and b name the same directory. git resolves links
// and short names in the paths it prints, so the folders themselves are
// compared when both exist.
func samePath(a, b string) bool {
	if ia, err := os.Stat(a); err == nil {
		if ib, err := os.Stat(b); err == nil {
			return os.SameFile(ia, ib)
		}
	}
	a = filepath.ToSlash(filepath.Clean(a))
	b = filepath.ToSlash(filepath.Clean(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// mergeBase returns the commit where branch left the repository's HEAD: HEAD
// itself may have moved on since the tree was created.
func mergeBase(ctx context.Context, repo, branch string) (string, error) {
	return gitOut(ctx, repo, "merge-base", "HEAD", "refs/heads/"+branch)
}

// Create makes a new worktree for repo in parent/name on branch lt/name,
// starting from the repository's HEAD. The name must match
// [namePattern], and neither the folder nor the branch may exist yet.
// The repository must be a work tree with at least one commit.
func Create(ctx context.Context, repo, parent, name string) (*Tree, error) {
	if !validName(name) {
		return nil, fmt.Errorf("invalid worktree name %q: must match %s", name, namePattern.String())
	}
	if !isWorkTree(ctx, repo) {
		return nil, fmt.Errorf("%s is not a git repository", repo)
	}
	base, err := headCommit(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("%s has no commits", repo)
	}
	dir := filepath.Join(parent, name)
	switch st, err := os.Stat(dir); {
	case err == nil && st.IsDir():
		return nil, fmt.Errorf("worktree folder %s already exists", dir)
	case err == nil:
		return nil, fmt.Errorf("worktree folder %s is not a directory", dir)
	case !os.IsNotExist(err):
		return nil, err
	}
	if st, err := os.Stat(parent); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("parent directory %s does not exist", parent)
		}
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("parent %s is not a directory", parent)
	}
	branch := "lt/" + name
	if refs, err := gitOut(ctx, repo, "for-each-ref", "refs/heads/"+branch); err != nil {
		return nil, err
	} else if refs != "" {
		return nil, fmt.Errorf("branch %s already exists", branch)
	}
	if _, err := gitOut(ctx, repo, "worktree", "add", "-b", branch, dir, base); err != nil {
		return nil, err
	}
	return &Tree{Name: name, Dir: dir, Branch: branch, Base: base, Repo: repo}, nil
}

// Open returns the Tree for a worktree that already exists at parent/name.
// The folder must be a registered worktree of repo checked out on branch
// lt/<name>. Base is the commit where that branch left the repository's
// HEAD; once the branch is merged, Diff and Files are empty.
func Open(ctx context.Context, repo, parent, name string) (*Tree, error) {
	if !validName(name) {
		return nil, fmt.Errorf("invalid worktree name %q: must match %s", name, namePattern.String())
	}
	dir := filepath.Join(parent, name)
	st, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("worktree %s does not exist", dir)
		}
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("worktree %s is not a directory", dir)
	}
	branch := "lt/" + name
	entries, err := worktreeList(ctx, repo)
	if err != nil {
		return nil, err
	}
	var target *worktreeEntry
	for i := range entries {
		if samePath(entries[i].path, dir) {
			target = &entries[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%s is not a worktree of %s", dir, repo)
	}
	if target.branch != "refs/heads/"+branch {
		return nil, fmt.Errorf("%s is checked out on %s, not %s", dir, target.branch, branch)
	}
	base, err := mergeBase(ctx, repo, branch)
	if err != nil {
		return nil, err
	}
	return &Tree{Name: name, Dir: dir, Branch: branch, Base: base, Repo: repo}, nil
}

// configValue reads one effective configuration value, "" when it is not set.
func configValue(ctx context.Context, dir, key string) string {
	out, err := gitOut(ctx, dir, "config", "--get", key)
	if err != nil {
		return ""
	}
	return out
}

// Commit stages everything in the tree and commits it with --no-verify and
// without signing, using the repository's configured identity or
// "LlamaTerm <lt@localhost>" when none is set. It returns the new commit
// hash and changed=false with no error when there is nothing to commit.
func (t *Tree) Commit(ctx context.Context, message string) (string, bool, error) {
	if strings.TrimSpace(message) == "" {
		return "", false, fmt.Errorf("empty commit message")
	}
	if err := t.checkLink(ctx); err != nil {
		return "", false, err
	}
	if err := t.dropCaches(ctx); err != nil {
		return "", false, err
	}
	if _, err := gitOut(ctx, t.Dir, "add", "-A"); err != nil {
		return "", false, err
	}
	status, err := gitOut(ctx, t.Dir, "status", "--porcelain", "--ignore-submodules=dirty")
	if err != nil {
		return "", false, err
	}
	if status == "" {
		return "", false, nil
	}
	name := configValue(ctx, t.Dir, "user.name")
	if name == "" {
		name = fallbackName
	}
	email := configValue(ctx, t.Dir, "user.email")
	if email == "" {
		email = fallbackEmail
	}
	args := []string{
		"-c", "user.name=" + name,
		"-c", "user.email=" + email,
		"commit", "--no-verify", "--no-gpg-sign", "-m", message,
	}
	if _, err := gitRun(ctx, t.Dir, args...); err != nil {
		return "", false, err
	}
	hash, err := gitOut(ctx, t.Dir, "rev-parse", "HEAD")
	if err != nil {
		return "", false, err
	}
	return hash, true, nil
}

// Diff returns the unified diff between Base and HEAD, binary patches
// included, in a form `git apply` reads whatever the user's diff settings.
func (t *Tree) Diff(ctx context.Context) (string, error) {
	if err := t.checkLink(ctx); err != nil {
		return "", err
	}
	return gitRun(ctx, t.Dir, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", t.Base, "HEAD")
}

// Files returns the paths changed between Base and HEAD, one per line in
// git's order. It returns nil when nothing changed.
func (t *Tree) Files(ctx context.Context) ([]string, error) {
	if err := t.checkLink(ctx); err != nil {
		return nil, err
	}
	out, err := gitRun(ctx, t.Dir, "-c", "core.quotepath=false", "diff", "--name-only", "--no-renames", "--no-ext-diff", t.Base, "HEAD")
	if err != nil {
		return nil, err
	}
	out = strings.TrimRight(out, "\n")
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

// cacheFile matches what running Python leaves behind. A project that does not
// ignore it would get it into the commit.
var cacheFile = regexp.MustCompile(`(^|/)(__pycache__|\.pytest_cache|\.mypy_cache|\.ruff_cache)/|\.py[co]$`)

// dropCaches deletes the caches in the tree that git does not track.
func (t *Tree) dropCaches(ctx context.Context) error {
	out, err := gitRun(ctx, t.Dir, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	for f := range strings.SplitSeq(out, "\x00") {
		if !cacheFile.MatchString(f) {
			continue
		}
		if err := os.Remove(filepath.Join(t.Dir, filepath.FromSlash(f))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// removeLinks deletes symlinks and, on Windows, folder junctions inside
// root without following them, so a later removal cannot reach through a
// link to files outside the tree. Go reports a junction as an irregular file,
// not as a symlink.
func removeLinks(root string) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return os.Remove(path)
		}
		return nil
	})
}

// Remove deletes the tree's folder with `git worktree remove --force` and,
// when deleteBranch is set, deletes its branch with `git branch -D`. Before
// removing it refuses when Dir is not a registered worktree of Repo, is
// the main worktree, or is checked out on a branch other than lt/<name>.
// Symlinks and junctions inside the tree are removed first so git never
// follows them out of the tree.
func (t *Tree) Remove(ctx context.Context, deleteBranch bool) error {
	entries, err := worktreeList(ctx, t.Repo)
	if err != nil {
		return err
	}
	var target *worktreeEntry
	mainPath := ""
	for i := range entries {
		if i == 0 {
			mainPath = entries[i].path
		}
		if samePath(entries[i].path, t.Dir) {
			target = &entries[i]
		}
	}
	if target == nil {
		return fmt.Errorf("%s is not a registered worktree of %s", t.Dir, t.Repo)
	}
	if samePath(target.path, mainPath) {
		return fmt.Errorf("%s is the main worktree of %s", t.Dir, t.Repo)
	}
	if target.branch != "refs/heads/"+t.Branch {
		return fmt.Errorf("%s is checked out on %s, not %s", t.Dir, target.branch, t.Branch)
	}
	if st, err := os.Lstat(t.Dir); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s is a link, not a folder", t.Dir)
	}
	// The registration may be out of date: the folder can be another one by now.
	if err := t.checkLink(ctx); err != nil {
		return err
	}
	if err := removeLinks(t.Dir); err != nil {
		return err
	}
	if _, err := gitOut(ctx, t.Repo, "worktree", "remove", "--force", t.Dir); err != nil {
		return err
	}
	if deleteBranch {
		if _, err := gitOut(ctx, t.Repo, "branch", "-D", t.Branch); err != nil {
			return err
		}
	}
	return nil
}

// List returns the live worktrees of repo whose branch is lt/<name>,
// sorted by name, with Base as in [Open].
func List(ctx context.Context, repo string) ([]Tree, error) {
	entries, err := worktreeList(ctx, repo)
	if err != nil {
		return nil, err
	}
	var trees []Tree
	const prefix = "refs/heads/lt/"
	for _, e := range entries {
		if !strings.HasPrefix(e.branch, prefix) {
			continue
		}
		name := strings.TrimPrefix(e.branch, prefix)
		base, err := mergeBase(ctx, repo, "lt/"+name)
		if err != nil {
			return nil, err
		}
		trees = append(trees, Tree{Name: name, Dir: filepath.FromSlash(e.path), Branch: "lt/" + name, Base: base, Repo: repo})
	}
	sort.Slice(trees, func(i, j int) bool { return trees[i].Name < trees[j].Name })
	return trees, nil
}

// Dirty reports whether repo's working tree has uncommitted changes,
// staged or not, including untracked files.
func Dirty(ctx context.Context, repo string) (bool, error) {
	out, err := gitOut(ctx, repo, "status", "--porcelain", "--ignore-submodules=dirty")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// Changed is like Dirty, but passes over untracked files. A merge leaves those
// alone: git refuses one that would write over them.
func Changed(ctx context.Context, repo string) (bool, error) {
	out, err := gitOut(ctx, repo, "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=dirty")
	return out != "", err
}

// checkLink makes sure that the tree still belongs to its repository. Its .git
// is a plain file an agent can write; one that points into the tree would
// make git run what a configuration of the agent's own says, and one that
// points to another worktree would commit onto that one's branch.
func (t *Tree) checkLink(ctx context.Context) error {
	common, err := gitOut(ctx, t.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	link := filepath.Join(t.Dir, ".git")
	st, err := os.Lstat(link)
	if err != nil {
		return err
	}
	changed := fmt.Errorf("%s was changed; refusing to run git there", link)
	if !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return changed
	}
	data, err := os.ReadFile(link)
	if err != nil {
		return err
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok || !samePath(filepath.Dir(target), filepath.Join(common, "worktrees")) {
		return changed
	}
	// Git keeps the way back to the tree in a place the agent cannot write.
	back, err := os.ReadFile(filepath.Join(target, "gitdir"))
	if err != nil {
		return changed
	}
	if own := strings.TrimSpace(string(back)); !samePath(own, link) {
		return changed
	}
	return nil
}
