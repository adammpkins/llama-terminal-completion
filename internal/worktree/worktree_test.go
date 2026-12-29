package worktree

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// devNullPath returns a path to the null device for GIT_CONFIG_GLOBAL.
func devNullPath() string {
	if runtime.GOOS == "windows" {
		return "NUL"
	}
	return "/dev/null"
}

// skipIfNoGit skips the test when no git binary is installed.
func skipIfNoGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

// writeFile writes data to path, creating parent directories.
func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repo is a scratch repository built under t.TempDir().
type repo struct {
	ctx    context.Context
	root   string // temp dir holding everything
	repo   string // the git repository directory
	parent string // directory where worktrees are created
}

// newRepo creates a repository with one initial commit containing README.md
// and old.txt. When identity is true, user.name and user.email are set in
// the repository's local configuration; otherwise they are absent from every
// scope the test can see.
func newRepo(t *testing.T, identity bool) *repo {
	t.Helper()
	skipIfNoGit(t)
	// Keep the tests independent of the machine's global and system git
	// configuration (identity, autocrlf, hooks, ...).
	t.Setenv("GIT_CONFIG_GLOBAL", devNullPath())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	r := &repo{ctx: context.Background()}
	r.root = t.TempDir()
	r.repo = filepath.Join(r.root, "repo")
	r.parent = filepath.Join(r.root, "parent")
	if err := os.MkdirAll(r.parent, 0o755); err != nil {
		t.Fatal(err)
	}
	r.run(t, r.root, "init", r.repo)
	if identity {
		r.run(t, r.repo, "config", "user.name", "Test User")
		r.run(t, r.repo, "config", "user.email", "test@example.com")
	}
	writeFile(t, filepath.Join(r.repo, "README.md"), "# test\n")
	writeFile(t, filepath.Join(r.repo, "old.txt"), "old content\n")
	r.run(t, r.repo, "add", "-A")
	args := []string{"commit", "-m", "initial"}
	if !identity {
		args = append([]string{"-c", "user.name=Seed", "-c", "user.email=seed@example.com"}, args...)
	}
	r.run(t, r.repo, args...)
	return r
}

// head returns the full hash of the repository's HEAD.
func (r *repo) head(t *testing.T) string {
	t.Helper()
	out, err := gitOut(r.ctx, r.repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// run executes git in dir and fails the test on non-zero exit.
func (r *repo) run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// checkTree asserts that tree has exactly the expected fields.
func checkTree(t *testing.T, tree *Tree, name, dir, branch, base, repoStr string) {
	t.Helper()
	if tree == nil {
		t.Fatal("tree is nil")
	}
	if tree.Name != name || tree.Dir != dir || tree.Branch != branch || tree.Base != base || tree.Repo != repoStr {
		t.Fatalf("tree = %+v, want Name=%q Dir=%q Branch=%q Base=%q Repo=%q",
			tree, name, dir, branch, base, repoStr)
	}
}

func TestCreateLeavesMainCheckoutUntouched(t *testing.T) {
	r := newRepo(t, true)
	dirty := filepath.Join(r.repo, "dirty.txt")
	writeFile(t, dirty, "uncommitted\n")
	readme := filepath.Join(r.repo, "README.md")
	before, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	base := r.head(t)

	tree, err := Create(r.ctx, r.repo, r.parent, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, tree, "alpha", filepath.Join(r.parent, "alpha"), "lt/alpha", base, r.repo)

	// The main checkout keeps its committed and uncommitted state.
	after, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("main README.md changed: %q", after)
	}
	if _, err := os.Stat(dirty); err != nil {
		t.Fatalf("uncommitted file missing from main checkout: %v", err)
	}
	// The worktree holds the base commit only: no uncommitted files.
	if _, err := os.Stat(filepath.Join(tree.Dir, "dirty.txt")); !os.IsNotExist(err) {
		t.Fatalf("uncommitted file leaked into worktree: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(tree.Dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# test\n" {
		t.Fatalf("worktree README.md = %q", got)
	}
}

func TestCreateRefusals(t *testing.T) {
	r := newRepo(t, true)
	cases := []struct {
		name   string
		repo   string
		parent string
		want   string
	}{
		{"Bad-Name", r.repo, r.parent, "invalid worktree name"},
		{"", r.repo, r.parent, "invalid worktree name"},
		{"-lead", r.repo, r.parent, "invalid worktree name"},
		{"under_score", r.repo, r.parent, "invalid worktree name"},
		{strings.Repeat("a", 62), r.repo, r.parent, "invalid worktree name"},
		{"ok", filepath.Join(r.root, "empty"), r.parent, "is not a git repository"},
	}
	for _, tc := range cases {
		if _, err := Create(r.ctx, tc.repo, tc.parent, tc.name); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Create(%q) error = %v, want contains %q", tc.name, err, tc.want)
		}
	}

	// A repository without commits.
	bare := filepath.Join(r.root, "nocommit")
	if err := exec.Command("git", "init", bare).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(r.ctx, bare, r.parent, "ok"); err == nil || !strings.Contains(err.Error(), "has no commits") {
		t.Errorf("Create on empty repo error = %v, want contains %q", err, "has no commits")
	}

	// Missing parent directory.
	missing := filepath.Join(r.root, "nope")
	if _, err := Create(r.ctx, r.repo, missing, "ok"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("Create with missing parent error = %v, want contains %q", err, "does not exist")
	}

	// Folder already exists as a directory.
	exists := filepath.Join(r.parent, "taken")
	if err := os.Mkdir(exists, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(r.ctx, r.repo, r.parent, "taken"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("Create over existing folder error = %v, want contains %q", err, "already exists")
	}
	_ = os.Remove(exists)

	// Folder path exists as a file.
	fileAt := filepath.Join(r.parent, "filey")
	writeFile(t, fileAt, "x\n")
	if _, err := Create(r.ctx, r.repo, r.parent, "filey"); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("Create over a file error = %v, want contains %q", err, "is not a directory")
	}
	_ = os.Remove(fileAt)

	// Branch already exists.
	r.run(t, r.repo, "branch", "lt/dup")
	if _, err := Create(r.ctx, r.repo, r.parent, "dup"); err == nil || !strings.Contains(err.Error(), "branch lt/dup already exists") {
		t.Errorf("Create over existing branch error = %v, want contains %q", err, "branch lt/dup already exists")
	}
}

func TestCommitDiffAndFiles(t *testing.T) {
	r := newRepo(t, true)
	tree, err := Create(r.ctx, r.repo, r.parent, "beta")
	if err != nil {
		t.Fatal(err)
	}

	// Nothing to commit yet.
	hash, changed, err := tree.Commit(r.ctx, "noop")
	if err != nil || changed || hash != "" {
		t.Fatalf("Commit on clean tree = %q, %v, %v; want empty, false, nil", hash, changed, err)
	}
	// An empty message is refused before touching the tree.
	if _, _, err := tree.Commit(r.ctx, "  "); err == nil || !strings.Contains(err.Error(), "empty commit message") {
		t.Fatalf("Commit with blank message error = %v, want contains %q", err, "empty commit message")
	}

	// New, modified and deleted files.
	writeFile(t, filepath.Join(tree.Dir, "new.txt"), "brand new text\n")
	writeFile(t, filepath.Join(tree.Dir, "README.md"), "# test\nchanged line\n")
	if err := os.Remove(filepath.Join(tree.Dir, "old.txt")); err != nil {
		t.Fatal(err)
	}

	hash, changed, err = tree.Commit(r.ctx, "agent work")
	if err != nil || !changed {
		t.Fatalf("Commit = %q, %v, %v; want hash, true, nil", hash, changed, err)
	}
	head, err := gitOut(r.ctx, tree.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if hash != head {
		t.Fatalf("Commit hash %q != HEAD %q", hash, head)
	}

	if who, err := gitOut(r.ctx, tree.Dir, "log", "-1", "--format=%an|%ae|%cn|%ce"); err != nil || who != "Test User|test@example.com|Test User|test@example.com" {
		t.Errorf("identity = %q, %v; want the one from the repository", who, err)
	}

	files, err := tree.Files(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{"README.md", "new.txt", "old.txt"}
	if len(files) != len(wantFiles) {
		t.Fatalf("Files = %v, want %v", files, wantFiles)
	}
	for i := range wantFiles {
		if files[i] != wantFiles[i] {
			t.Fatalf("Files = %v, want %v", files, wantFiles)
		}
	}

	diff, err := tree.Diff(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := gitOut(r.ctx, tree.Dir, "diff", "--binary", tree.Base, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if diff != raw+"\n" {
		t.Fatalf("Diff differs from git diff output:\n%q\n---\n%q", diff, raw)
	}
	for _, want := range []string{
		"diff --git a/README.md b/README.md",
		"+changed line",
		"diff --git a/new.txt b/new.txt",
		"new file mode 100644",
		"+brand new text",
		"diff --git a/old.txt b/old.txt",
		"deleted file mode 100644",
		"-old content",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("Diff missing %q:\n%s", want, diff)
		}
	}

	// Committing again with nothing new reports changed=false.
	if _, changed, err := tree.Commit(r.ctx, "again"); err != nil || changed {
		t.Fatalf("second Commit = %v, %v; want false, nil", changed, err)
	}
}

func TestCommitFallsBackToLlamaTermIdentity(t *testing.T) {
	skipIfNoGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", devNullPath())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	parent := filepath.Join(root, "parent")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &repo{ctx: context.Background()}
	r.run(t, root, "init", repoDir)
	writeFile(t, filepath.Join(repoDir, "README.md"), "# test\n")
	r.run(t, repoDir, "add", "-A")
	r.run(t, repoDir, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "-m", "initial")

	tree, err := Create(context.Background(), repoDir, parent, "solo")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tree.Dir, "change.txt"), "changed\n")
	if _, changed, err := tree.Commit(context.Background(), "fallback"); err != nil || !changed {
		t.Fatalf("Commit = %v, %v; want true, nil", changed, err)
	}
	cmd := exec.Command("git", "log", "-1", "--format=%an|%ae|%cn|%ce")
	cmd.Dir = tree.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "LlamaTerm|lt@localhost|LlamaTerm|lt@localhost" {
		t.Fatalf("identity = %q, want LlamaTerm|lt@localhost|LlamaTerm|lt@localhost", got)
	}
}

func TestRemoveDeletesTreeAndBranch(t *testing.T) {
	r := newRepo(t, true)
	tree, err := Create(r.ctx, r.repo, r.parent, "gamma")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tree.Dir, "stray.txt"), "uncommitted\n")
	if err := tree.Remove(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tree.Dir); !os.IsNotExist(err) {
		t.Fatalf("worktree folder still exists: %v", err)
	}
	refs, err := gitOut(r.ctx, r.repo, "for-each-ref", "refs/heads/lt/gamma")
	if err != nil {
		t.Fatal(err)
	}
	if refs != "" {
		t.Fatalf("branch lt/gamma still exists: %q", refs)
	}
	entries, err := worktreeList(r.ctx, r.repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !samePath(entries[0].path, r.repo) {
		t.Fatalf("worktrees after Remove = %+v, want only the main one", entries)
	}
}

func TestRemoveDoesNotFollowSymlinks(t *testing.T) {
	r := newRepo(t, true)
	tree, err := Create(r.ctx, r.repo, r.parent, "delta")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(r.root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "precious.txt")
	writeFile(t, target, "keep me\n")
	link := filepath.Join(tree.Dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks are not allowed here: %v", err)
	}
	if err := tree.Remove(r.ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Fatalf("symlink survived Remove: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("file outside the tree was removed through the symlink: %v", err)
	}
	if string(data) != "keep me\n" {
		t.Fatalf("file outside the tree changed: %q", data)
	}
	// deleteBranch=false keeps the branch.
	refs, err := gitOut(r.ctx, r.repo, "for-each-ref", "refs/heads/lt/delta")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(refs) == "" {
		t.Fatal("branch lt/delta was deleted although deleteBranch is false")
	}
}

func TestRemoveRefusals(t *testing.T) {
	r := newRepo(t, true)
	ctx := r.ctx

	// Not a registered worktree of the repository.
	stray := &Tree{Name: "x", Dir: filepath.Join(r.root, "nowhere"), Branch: "lt/x", Repo: r.repo}
	if err := stray.Remove(ctx, false); err == nil || !strings.Contains(err.Error(), "not a registered worktree") {
		t.Errorf("Remove of unregistered dir error = %v, want contains %q", err, "not a registered worktree")
	}

	// The main worktree itself.
	main := &Tree{Name: "main", Dir: r.repo, Branch: "lt/main", Repo: r.repo}
	if err := main.Remove(ctx, false); err == nil || !strings.Contains(err.Error(), "is the main worktree") {
		t.Errorf("Remove of main worktree error = %v, want contains %q", err, "is the main worktree")
	}

	// A registered worktree on a different branch.
	other := filepath.Join(r.parent, "other")
	r.run(t, r.repo, "worktree", "add", "-b", "feature", other)
	defer cleanupWorktree(t, r.repo, other, "feature")
	wrong := &Tree{Name: "other", Dir: other, Branch: "lt/other", Repo: r.repo}
	if err := wrong.Remove(ctx, false); err == nil || !strings.Contains(err.Error(), "checked out on refs/heads/feature, not lt/other") {
		t.Errorf("Remove on wrong branch error = %v, want contains %q", err, "checked out on refs/heads/feature, not lt/other")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("refused Remove deleted the folder: %v", err)
	}
}

// cleanupWorktree removes a helper worktree and its branch, ignoring errors:
// it only runs in defer, where failing the test would mask the real result.
func cleanupWorktree(t *testing.T, repoDir, dir, branch string) {
	t.Helper()
	cmd := exec.Command("git", "worktree", "remove", "--force", dir)
	cmd.Dir = repoDir
	_ = cmd.Run()
	cmd = exec.Command("git", "branch", "-D", branch)
	cmd.Dir = repoDir
	_ = cmd.Run()
}

func TestOpen(t *testing.T) {
	r := newRepo(t, true)
	created, err := Create(r.ctx, r.repo, r.parent, "omega")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.parent, "omega")
	opened, err := Open(r.ctx, r.repo, r.parent, "omega")
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, opened, "omega", dir, "lt/omega", created.Base, r.repo)

	// After the repository advances, Base is still where the branch began.
	writeFile(t, filepath.Join(r.repo, "upstream.txt"), "upstream\n")
	r.run(t, r.repo, "add", "-A")
	r.run(t, r.repo, "commit", "-m", "upstream")
	opened, err = Open(r.ctx, r.repo, r.parent, "omega")
	if err != nil {
		t.Fatal(err)
	}
	if opened.Base != created.Base {
		t.Fatalf("opened.Base = %q, want %q", opened.Base, created.Base)
	}

	// Refusals.
	if _, err := Open(r.ctx, r.repo, r.parent, "ghost"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("Open of missing worktree error = %v, want contains %q", err, "does not exist")
	}
	plain := filepath.Join(r.root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(r.ctx, r.repo, r.root, "plain"); err == nil || !strings.Contains(err.Error(), "is not a worktree of") {
		t.Errorf("Open of plain folder error = %v, want contains %q", err, "is not a worktree of")
	}
	other := filepath.Join(r.parent, "other")
	r.run(t, r.repo, "worktree", "add", "-b", "feature", other)
	defer cleanupWorktree(t, r.repo, other, "feature")
	if _, err := Open(r.ctx, r.repo, r.parent, "other"); err == nil || !strings.Contains(err.Error(), "checked out on refs/heads/feature, not lt/other") {
		t.Errorf("Open on wrong branch error = %v, want contains %q", err, "checked out on refs/heads/feature, not lt/other")
	}
	if _, err := Open(r.ctx, r.repo, r.parent, "Bad_Name"); err == nil || !strings.Contains(err.Error(), "invalid worktree name") {
		t.Errorf("Open with bad name error = %v, want contains %q", err, "invalid worktree name")
	}
}

func TestListIgnoresOtherWorktrees(t *testing.T) {
	r := newRepo(t, true)
	for _, name := range []string{"zeta", "alpha"} {
		if _, err := Create(r.ctx, r.repo, r.parent, name); err != nil {
			t.Fatal(err)
		}
	}
	// Worktrees that are not ours: another branch and a detached one.
	feature := filepath.Join(r.parent, "feature")
	r.run(t, r.repo, "worktree", "add", "-b", "feature", feature)
	defer cleanupWorktree(t, r.repo, feature, "feature")
	detached := filepath.Join(r.parent, "detached")
	r.run(t, r.repo, "worktree", "add", "--detach", detached)
	defer func() {
		cmd := exec.Command("git", "worktree", "remove", "--force", detached)
		cmd.Dir = r.repo
		_ = cmd.Run()
	}()

	trees, err := List(r.ctx, r.repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 2 {
		t.Fatalf("List = %+v, want exactly the two lt/ worktrees", trees)
	}
	base := r.head(t)
	want := []Tree{
		{Name: "alpha", Dir: filepath.Join(r.parent, "alpha"), Branch: "lt/alpha", Base: base, Repo: r.repo},
		{Name: "zeta", Dir: filepath.Join(r.parent, "zeta"), Branch: "lt/zeta", Base: base, Repo: r.repo},
	}
	for i := range want {
		// git names the real folder; the temporary one can be reached through a
		// link (macOS) or a short name (Windows).
		for _, dir := range []*string{&trees[i].Dir, &want[i].Dir} {
			if *dir, err = filepath.EvalSymlinks(*dir); err != nil {
				t.Fatal(err)
			}
		}
		if trees[i] != want[i] {
			t.Fatalf("List[%d] = %+v, want %+v", i, trees[i], want[i])
		}
	}
}

func TestDirty(t *testing.T) {
	r := newRepo(t, true)
	dirty, err := Dirty(r.ctx, r.repo)
	if err != nil {
		t.Fatal(err)
	}
	if dirty {
		t.Fatal("fresh repository reported dirty")
	}
	writeFile(t, filepath.Join(r.repo, "untracked.txt"), "new\n")
	dirty, err = Dirty(r.ctx, r.repo)
	if err != nil {
		t.Fatal(err)
	}
	if !dirty {
		t.Fatal("untracked file not reported dirty")
	}
	r.run(t, r.repo, "add", "-A")
	r.run(t, r.repo, "commit", "-m", "clean up")
	dirty, err = Dirty(r.ctx, r.repo)
	if err != nil {
		t.Fatal(err)
	}
	if dirty {
		t.Fatal("committed repository reported dirty")
	}
}

func TestRemoveDoesNotFollowJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	r := newRepo(t, true)
	tree, err := Create(r.ctx, r.repo, r.parent, "junction")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(r.root, "outside")
	precious := filepath.Join(outside, "precious.txt")
	writeFile(t, precious, "keep me\n")
	link := filepath.Join(tree.Dir, "node_modules")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	if err := removeLinks(tree.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("the junction is still there for git to follow: %v", err)
	}
	if err := tree.Remove(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(precious); err != nil {
		t.Errorf("a file outside the tree is gone: %v", err)
	}
}

func TestOpenAndListAfterTheRepositoryMovedOn(t *testing.T) {
	r := newRepo(t, true)
	made, err := Create(r.ctx, r.repo, r.parent, "older")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(made.Dir, "agent.txt"), "from the agent\n")
	if _, _, err := made.Commit(r.ctx, "agent work"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.repo, "user.txt"), "from the user\n")
	r.run(t, r.repo, "add", "-A")
	r.run(t, r.repo, "commit", "-m", "user work")

	opened, err := Open(r.ctx, r.repo, r.parent, "older")
	if err != nil {
		t.Fatal(err)
	}
	files, err := opened.Files(r.ctx)
	if err != nil || len(files) != 1 || files[0] != "agent.txt" {
		t.Errorf("Files = %v, %v; want only the agent's change", files, err)
	}
	all, err := List(r.ctx, r.repo)
	if err != nil || len(all) != 1 || all[0].Base != made.Base {
		t.Errorf("List = %+v, %v; want base %s", all, err, made.Base)
	}
}

func TestCommitDoesNotRunHooks(t *testing.T) {
	r := newRepo(t, true)
	hook := filepath.Join(r.repo, ".git", "hooks", "post-commit")
	writeFile(t, hook, "#!/bin/sh\ntouch hook-ran\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	tree, err := Create(r.ctx, r.repo, r.parent, "hooked")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tree.Dir, "a.txt"), "a\n")
	if _, _, err := tree.Commit(r.ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tree.Dir, "hook-ran")); !os.IsNotExist(err) {
		t.Errorf("the post-commit hook ran: %v", err)
	}
}

func TestCommitRefusesAnotherRepository(t *testing.T) {
	r := newRepo(t, true)
	tree, err := Create(r.ctx, r.repo, r.parent, "moved")
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(tree.Dir, "own")
	if err := os.Mkdir(own, 0o755); err != nil {
		t.Fatal(err)
	}
	r.run(t, own, "init")
	writeFile(t, filepath.Join(tree.Dir, ".git"), "gitdir: "+filepath.ToSlash(filepath.Join(own, ".git"))+"\n")
	if _, _, err := tree.Commit(r.ctx, "work"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("err = %v", err)
	}
}

func TestAWorktreeCannotPoseAsAnother(t *testing.T) {
	r := newRepo(t, true)
	mine, err := Create(r.ctx, r.repo, r.parent, "mine")
	if err != nil {
		t.Fatal(err)
	}
	other, err := Create(r.ctx, r.repo, r.parent, "other")
	if err != nil {
		t.Fatal(err)
	}
	link, err := os.ReadFile(filepath.Join(other.Dir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(mine.Dir, ".git"), string(link))
	writeFile(t, filepath.Join(mine.Dir, "new.txt"), "x")
	if _, _, err := mine.Commit(r.ctx, "work"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("Commit: %v", err)
	}
	if err := mine.Remove(r.ctx, true); err == nil {
		t.Error("removed a folder that is not the worktree any more")
	}
	if _, err := os.Stat(filepath.Join(mine.Dir, "new.txt")); err != nil {
		t.Error(err)
	}
}

func TestCommitRunsNoFiltersOfTheRepository(t *testing.T) {
	r := newRepo(t, true)
	trace := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	r.run(t, r.repo, "config", "filter.x.clean", "echo clean >> '"+trace+"'; cat")
	r.run(t, r.repo, "config", "filter.x.smudge", "echo smudge >> '"+trace+"'; cat")
	r.run(t, r.repo, "config", "core.fsmonitor", "echo fsmonitor >> '"+trace+"'; false")
	tree, err := Create(r.ctx, r.repo, r.parent, "plain")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tree.Dir, ".gitattributes"), "* filter=x\n")
	writeFile(t, filepath.Join(tree.Dir, "new.txt"), "x")
	if _, changed, err := tree.Commit(r.ctx, "work"); err != nil || !changed {
		t.Fatalf("changed = %v, err = %v", changed, err)
	}
	if ran, err := os.ReadFile(trace); err == nil {
		t.Errorf("programs of the repository ran:\n%s", ran)
	}
}

func TestCommitLeavesCachesOut(t *testing.T) {
	skipIfNoGit(t)
	r := newRepo(t, true)
	writeFile(t, filepath.Join(r.repo, "kept", "__pycache__", "tracked.pyc"), "old")
	r.run(t, r.repo, "add", "-A")
	r.run(t, r.repo, "commit", "-m", "a cache somebody committed")
	ctx := context.Background()
	tree, err := Create(ctx, r.repo, t.TempDir(), "job")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"sum.py", "__pycache__/sum.cpython-313.pyc", "pkg/.pytest_cache/v/x", "pkg/loose.pyc", "kept/__pycache__/tracked.pyc"} {
		writeFile(t, filepath.Join(tree.Dir, filepath.FromSlash(f)), "new")
	}
	if _, made, err := tree.Commit(ctx, "work"); err != nil || !made {
		t.Fatalf("Commit = %v, %v", made, err)
	}
	files, err := tree.Files(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(files, " "); got != "kept/__pycache__/tracked.pyc sum.py" {
		t.Errorf("committed %q", got)
	}
	if dirty, err := Dirty(ctx, tree.Dir); err != nil || dirty {
		t.Errorf("the tree is dirty after the commit (%v, %v), so the job could not be merged", dirty, err)
	}
}
