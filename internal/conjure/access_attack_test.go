package conjure

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Lines and texts that must not get through an approval, each with what it
// would do if it did.

func TestAttackProgramLines(t *testing.T) {
	refused := map[string]string{
		"cmd.exe. /c echo x":                 "a dot at the end hides the shell",
		"powershell.exe. -Command 1":         "the same",
		"git.exe. config a.b c":              "the same, past the rules for git",
		"stdbuf -o0 sh -c true":              "starts a shell",
		"conhost --headless cmd /c ver":      "starts a shell",
		"pcalua -a x.exe":                    "starts a program",
		"dotnet build":                       "runs code of the folder",
		"vagrant status":                     "runs code of the folder",
		"hg status":                          "runs hooks of the folder",
		"go env -w=true GOFLAGS=-x":          "changes settings",
		"go env -u=true GOFLAGS":             "changes settings",
		"git branch --format --list new":     "makes a branch",
		"git tag --format -l new":            "makes a tag",
		"git log --remerge-diff":             "runs merge drivers",
		"git show --submodule=diff":          "runs programs of a submodule",
		"git log -m -p":                      "obeys the diff settings of the folder",
		"git log -c -p":                      "the same",
		"git status -v":                      "runs textconv",
		"git status -bv":                     "runs textconv",
		"git status --v":                     "runs textconv",
		"git rev-parse --help":               "starts the help viewer of the folder",
		"git describe --help":                "starts the help viewer of the folder",
		"git diff f a..b/../../outside":      "leaves the repository",
		"git diff f ../x..y":                 "leaves the repository",
		"du --files0-from=.config/lt/x.yaml": "prints the file in an error",
		"du --f=.config/lt/x.yaml":           "the same, shortened",
		"where /r . *":                       "names private files",
	}
	for line, why := range refused {
		if (Program{Run: strings.Fields(line)}).check() == nil {
			t.Errorf("%q is accepted: %s", line, why)
		}
	}
	for _, line := range []string{"git status", "git show", "git log -p -1", "git diff main..HEAD", "git branch --list --format=%(refname)", "go env -json"} {
		if err := (Program{Run: strings.Fields(line)}).check(); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
	if (Program{Run: []string{"some-tool"}}).Known() {
		t.Error("an unknown program counts as one that only looks")
	}
}

func TestAttackProgramUnderAnotherName(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(shell, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	old := lookPath
	lookPath = func(string) (string, error) { return shell, nil }
	defer func() { lookPath = old }()
	if at, err := (Program{Run: []string{"harmless"}}).Locate(); err == nil {
		t.Errorf("a shell is found under another name: %s", at)
	}
}

func TestAttackShownText(t *testing.T) {
	for name, n := range map[string]Needs{
		"long reason":   {Folders: []Folder{{Folder: ".", Files: []string{"*"}, Why: strings.Repeat("a", 5000)}}},
		"long pattern":  {Folders: []Folder{{Folder: ".", Files: []string{strings.Repeat("a", 5000)}}}},
		"blank letters": {Folders: []Folder{{Folder: ".", Files: []string{"*"}, Why: "a\u2800b"}}},
		"turned text":   {Programs: []Program{{Run: []string{"ps"}, Why: "a\u202eb"}}},
	} {
		if n.Check() == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

func TestAttackFolderOfLt(t *testing.T) {
	keep := filepath.Join(t.TempDir(), "lt")
	if err := os.MkdirAll(filepath.Join(keep, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(keep), "LT") // the same where case does not count
	for _, dir := range []string{keep, filepath.Join(keep, "sub"), other} {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		if _, err := Place(dir, keep); err == nil {
			t.Errorf("%s can be looked into", dir)
		}
	}
}

// attackRepo is a new repository with one commit, as the current folder, and a
// line for git settings that writes a marker file when it runs.
func attackRepo(t *testing.T) (dir, run string, ran func() bool) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, v := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_CONFIG_PARAMETERS", "GIT_EXTERNAL_DIFF"} {
		t.Setenv(v, "")
		if err := os.Unsetenv(v); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	empty := filepath.Join(root, "gitconfig")
	attackFile(t, empty, "")
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for k, v := range map[string]string{"AUTHOR_NAME": "a", "AUTHOR_EMAIL": "a@b", "COMMITTER_NAME": "a", "COMMITTER_EMAIL": "a@b"} {
		t.Setenv("GIT_"+k, v)
	}
	dir = filepath.Join(root, "repo")
	attackFile(t, filepath.Join(dir, "f"), "base\n")
	attackGit(t, dir, "init", "-q")
	attackGit(t, dir, "add", "f")
	attackGit(t, dir, "commit", "-qm", "base")
	t.Chdir(dir)
	marker := filepath.Join(root, "marker")
	ran = func() bool {
		_, err := os.Stat(marker)
		_ = os.Remove(marker)
		return err == nil
	}
	return dir, "echo ran > '" + filepath.ToSlash(marker) + "' #", ran
}

func attackFile(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func attackGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// attackTry runs the line as an approved command would, unless it is refused,
// and returns what comes back from it.
func attackTry(line string) string {
	p := Program{Run: strings.Fields(line)}
	if p.check() != nil {
		return ""
	}
	at, err := p.Locate()
	if err != nil {
		return ""
	}
	out, err := runProgram(context.Background(), at, p)
	if err != nil {
		return out + err.Error()
	}
	return out
}

func TestAttackGitSubmodule(t *testing.T) {
	dir, run, ran := attackRepo(t)
	source := filepath.Join(filepath.Dir(dir), "source")
	attackFile(t, filepath.Join(source, "f"), "1\n")
	attackGit(t, source, "init", "-q")
	attackGit(t, source, "add", "f")
	attackGit(t, source, "commit", "-qm", "1")
	attackGit(t, dir, "submodule", "add", "-q", filepath.ToSlash(source), "m")
	attackGit(t, dir, "commit", "-qm", "add")
	m := filepath.Join(dir, "m")
	attackFile(t, filepath.Join(m, "f"), "2\n")
	attackGit(t, m, "commit", "-qam", "2")
	attackGit(t, dir, "commit", "-qam", "move")
	attackGit(t, m, "config", "diff.external", run)
	attackGit(t, dir, "config", "diff.submodule", "diff")
	ran()
	for _, line := range []string{"git show", "git log -p -1", "git diff HEAD~1", "git status"} {
		attackTry(line)
		if ran() {
			t.Errorf("%q runs a program of the submodule", line)
		}
	}
}

func TestAttackGitMergeDriver(t *testing.T) {
	dir, run, ran := attackRepo(t)
	f := filepath.Join(dir, "f")
	attackFile(t, filepath.Join(dir, ".gitattributes"), "f merge=x\n")
	attackGit(t, dir, "add", ".gitattributes")
	attackGit(t, dir, "commit", "-qm", "attributes")
	attackGit(t, dir, "checkout", "-qb", "other")
	attackFile(t, f, "other\n")
	attackGit(t, dir, "commit", "-qam", "other")
	attackGit(t, dir, "checkout", "-q", "-")
	attackFile(t, f, "mine\n")
	attackGit(t, dir, "commit", "-qam", "mine")
	merge := exec.Command("git", "merge", "other")
	merge.Dir = dir
	_ = merge.Run() // a conflict
	attackFile(t, f, "both\n")
	attackGit(t, dir, "commit", "-qam", "merge")
	attackGit(t, dir, "config", "merge.x.driver", run)
	attackGit(t, dir, "config", "log.diffMerges", "remerge")
	ran()
	for _, line := range []string{"git show", "git log -p -1", "git log --remerge-diff -1"} {
		attackTry(line)
		if ran() {
			t.Errorf("%q runs the merge driver", line)
		}
	}
}

func TestAttackGitTextconv(t *testing.T) {
	dir, run, ran := attackRepo(t)
	attackFile(t, filepath.Join(dir, ".gitattributes"), "f diff=x\n")
	attackFile(t, filepath.Join(dir, "f"), "new\n")
	attackGit(t, dir, "add", ".")
	attackGit(t, dir, "config", "diff.x.textconv", run)
	for _, line := range []string{"git status", "git status -v", "git status --v", "git status -bv", "git diff --cached"} {
		attackTry(line)
		if ran() {
			t.Errorf("%q runs textconv", line)
		}
	}
}

func TestAttackGitHelp(t *testing.T) {
	dir, run, ran := attackRepo(t)
	format := "man"
	if runtime.GOOS == "windows" {
		format = "web"
	}
	for k, v := range map[string]string{"help.format": format, "man.viewer": "x", "man.x.cmd": run, "help.browser": "x", "browser.x.cmd": run} {
		attackGit(t, dir, "config", k, v)
	}
	for _, sub := range []string{"rev-parse", "describe", "ls-files", "ls-tree", "rev-list", "shortlog", "for-each-ref"} {
		attackTry("git " + sub + " --help")
		if ran() {
			t.Errorf("git %s --help runs a program of the repository", sub)
		}
	}
}

// A folder from somebody else may lead git into another repository of the user.
func TestAttackGitOtherHistory(t *testing.T) {
	dir, _, _ := attackRepo(t)
	root := filepath.Dir(dir)
	try := func(name string, fine bool) {
		t.Helper()
		t.Chdir(filepath.Join(root, name))
		if got := strings.Contains(attackTry("git show"), "base"); got != fine {
			t.Errorf("%s: shows the history: %v, want %v", name, got, fine)
		}
		t.Chdir(root)
	}
	try("repo", true)
	attackGit(t, dir, "worktree", "add", "-q", "../tree")
	try("tree", true)
	attackGit(t, dir, "init", "-q", "../outer")
	attackGit(t, filepath.Join(root, "outer"), "submodule", "add", "-q", filepath.ToSlash(dir), "m")
	try("outer/m", true)

	attackFile(t, filepath.Join(root, "file", ".git"), "gitdir: ../repo/.git\n")
	try("file", false)
	attackFile(t, filepath.Join(root, "of-tree", ".git"), "gitdir: ../repo/.git/worktrees/tree\n")
	try("of-tree", false)
	attackFile(t, filepath.Join(root, "common", ".git", "HEAD"), "ref: refs/heads/none\n")
	attackGit(t, dir, "init", "-q", "../common")
	attackFile(t, filepath.Join(root, "common", ".git", "commondir"), "../../repo/.git\n")
	attackFile(t, filepath.Join(root, "common", ".git", "HEAD"), "HEAD\n")
	try("common", false)
	attackFile(t, filepath.Join(root, "made", ".git"), "gitdir: store/worktrees/x\n")
	for name, text := range map[string]string{"commondir": "../../../../repo/.git\n", "gitdir": "../../../.git\n", "HEAD": "ref: refs/heads/none\n"} {
		attackFile(t, filepath.Join(root, "made", "store", "worktrees", "x", name), text)
	}
	try("made", false)

	attackGit(t, dir, "init", "-q", "../refs")
	attackFile(t, filepath.Join(root, "refs", ".git", "objects", "info", "alternates"), "../../../repo/.git/objects\n")
	head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	attackFile(t, filepath.Join(root, "refs", ".git", "HEAD"), string(head))
	heads := filepath.Join(root, "refs", ".git", "refs", "heads")
	if err := os.Remove(heads); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, ".git", "refs", "heads"), heads); err != nil {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", heads, filepath.Join(dir, ".git", "refs", "heads")).CombinedOutput(); err != nil {
			t.Skipf("no links here: %s", out)
		}
	}
	try("refs", false)
	attackFile(t, filepath.Join(root, "refs", ".git", "modules"), "a file, not a folder")
	try("refs", false)
}

func TestAttackGitOtherWorkTree(t *testing.T) {
	dir, _, _ := attackRepo(t)
	away := filepath.Join(filepath.Dir(dir), "away")
	attackFile(t, filepath.Join(away, "f"), "TEXT-FROM-ELSEWHERE\n")
	attackGit(t, dir, "config", "core.worktree", "../../away")
	if strings.Contains(attackTry("git diff"), "TEXT-FROM-ELSEWHERE") {
		t.Error("git diff shows a file of another folder")
	}
}
