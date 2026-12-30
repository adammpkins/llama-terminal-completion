package githooks

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// wantBlock renders the exact block Install must produce, independently of
// renderBlock, so the tests pin the on-disk format.
func wantBlock(hook, command string, blocking bool) string {
	state := "no"
	if blocking {
		state = "yes"
	}
	stdin := ""
	if hook == "pre-push" {
		stdin = " </dev/null"
	}
	run := "    LT_HOOK=1 " + command + stdin
	var b strings.Builder
	b.WriteString("# >>> lt >>>\n")
	b.WriteString("# lt-hook: " + hook + "\n")
	b.WriteString("# lt-command: " + command + "\n")
	b.WriteString("# lt-blocking: " + state + "\n")
	b.WriteString("if command -v lt >/dev/null 2>&1 && [ -z \"${LT_HOOK:-}\" ]; then\n")
	if blocking {
		b.WriteString(run + "\n")
		b.WriteString("    status=$?\n")
		b.WriteString("    if [ \"$status\" -ne 0 ]; then\n")
		b.WriteString("        exit \"$status\"\n")
		b.WriteString("    fi\n")
		b.WriteString("elif [ -z \"${LT_HOOK:-}\" ]; then\n")
		b.WriteString("    echo \"lt is not on the PATH: the " + hook + " check did not run\" >&2\n")
	} else {
		b.WriteString(run + " || :\n")
	}
	b.WriteString("fi\n")
	b.WriteString("# <<< lt <<<\n")
	return b.String()
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstallCreatesNewHook(t *testing.T) {
	dir := t.TempDir()
	a := Action{Hook: "pre-commit", Command: `lt ci "fix lint"`, Blocking: true}
	if err := Install(dir, a); err != nil {
		t.Fatalf("Install: %v", err)
	}
	want := "#!/bin/sh\n" + wantBlock("pre-commit", `lt ci "fix lint"`, true)
	if got := readFile(t, dir, "pre-commit"); got != want {
		t.Errorf("hook file = %q, want %q", got, want)
	}
	st, err := os.Stat(filepath.Join(dir, "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows does not honour permission bits on ordinary files.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o755 {
		t.Errorf("mode = %o, want 755", st.Mode().Perm())
	}
}

func TestInstallIntoExistingShellHook(t *testing.T) {
	cases := []struct {
		name     string
		existing string
	}{
		{"sh with early exit", "#!/bin/sh\nset -e\nexit 0\n"},
		{"bash", "#!/bin/bash\necho start\necho end\n"},
		{"env sh", "#!/usr/bin/env sh\necho x\n"},
		{"no trailing newline", "#!/bin/sh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "pre-commit", tc.existing)
			if err := Install(dir, Action{Hook: "pre-commit", Command: "lt ci", Blocking: false}); err != nil {
				t.Fatalf("Install: %v", err)
			}
			head, rest := tc.existing, ""
			if i := strings.IndexByte(tc.existing, '\n'); i >= 0 {
				head, rest = tc.existing[:i+1], tc.existing[i+1:]
			} else {
				head += "\n"
			}
			want := head + wantBlock("pre-commit", "lt ci", false) + rest
			if got := readFile(t, dir, "pre-commit"); got != want {
				t.Errorf("hook file = %q, want %q", got, want)
			}
		})
	}
}

func TestInstallRefusesNonShellHook(t *testing.T) {
	cases := []struct {
		name     string
		existing string
	}{
		{"python", "#!/usr/bin/python3\nprint('hi')\n"},
		{"node", "#!/usr/bin/env node\nconsole.log(1)\n"},
		{"no shebang", "echo not a script\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "pre-push", tc.existing)
			err := Install(dir, Action{Hook: "pre-push", Command: "lt ci"})
			if err == nil {
				t.Fatal("Install: want error, got nil")
			}
			if !strings.Contains(err.Error(), "not a shell") {
				t.Errorf("error %q does not say the file is not a shell", err)
			}
			if got := readFile(t, dir, "pre-push"); got != tc.existing {
				t.Errorf("file changed: got %q, want %q", got, tc.existing)
			}
		})
	}
}

func TestInstallRejectsBadAction(t *testing.T) {
	cases := []struct {
		name    string
		a       Action
		wantErr string
	}{
		{"unknown hook", Action{Hook: "commit-msg", Command: "lt ci"}, "unknown hook"},
		{"newline in command", Action{Hook: "pre-commit", Command: "lt\nci"}, "one line"},
		{"carriage return in command", Action{Hook: "pre-commit", Command: "lt\rci"}, "one line"},
		{"NUL in command", Action{Hook: "pre-commit", Command: "lt\x00ci"}, "NUL"},
		{"blocking post-commit", Action{Hook: "post-commit", Command: "lt ci", Blocking: true}, "cannot block"},
		{"empty command", Action{Hook: "pre-commit", Command: ""}, "must not be empty"},
		{"block marker in command", Action{Hook: "pre-commit", Command: "# <<< lt <<<"}, "markers"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			err := Install(dir, tc.a)
			if err == nil {
				t.Fatal("Install: want error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err, tc.wantErr)
			}
			if _, statErr := os.Stat(filepath.Join(dir, tc.a.Hook)); !errors.Is(statErr, os.ErrNotExist) {
				t.Error("hook file was created for a rejected action")
			}
		})
	}
}

func TestInstallReplacesBlock(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir, Action{Hook: "pre-commit", Command: "lt old", Blocking: true}); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir, Action{Hook: "pre-commit", Command: `lt new "arg"`, Blocking: false}); err != nil {
		t.Fatal(err)
	}
	want := "#!/bin/sh\n" + wantBlock("pre-commit", `lt new "arg"`, false)
	got := readFile(t, dir, "pre-commit")
	if got != want {
		t.Errorf("hook file = %q, want %q", got, want)
	}
	if n := strings.Count(got, "# >>> lt >>>"); n != 1 {
		t.Errorf("block count = %d, want 1", n)
	}
}

func TestInstallKeepsCRLFOutsideBlock(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "pre-commit", "#!/bin/sh\r\nexit 0\r\n")
	if err := Install(dir, Action{Hook: "pre-commit", Command: "lt ci", Blocking: true}); err != nil {
		t.Fatal(err)
	}
	want := "#!/bin/sh\r\n" + wantBlock("pre-commit", "lt ci", true) + "exit 0\r\n"
	if got := readFile(t, dir, "pre-commit"); got != want {
		t.Errorf("hook file = %q, want %q", got, want)
	}
}

func TestBlockShape(t *testing.T) {
	dir := t.TempDir()
	for _, a := range []Action{
		{Hook: "pre-commit", Command: "lt ci", Blocking: true},
		{Hook: "post-commit", Command: "lt ci", Blocking: false},
		{Hook: "pre-push", Command: "lt ci", Blocking: true},
	} {
		if err := Install(dir, a); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"pre-commit":  readFile(t, dir, "pre-commit"),
		"post-commit": readFile(t, dir, "post-commit"),
		"pre-push":    readFile(t, dir, "pre-push"),
	}
	for name, got := range files {
		for _, want := range []string{"command -v lt", "${LT_HOOK:-}", "LT_HOOK=1"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: block misses %q", name, want)
			}
		}
		if strings.Contains(got, "\r\n") {
			t.Errorf("%s: block uses CRLF line endings", name)
		}
	}
	if !strings.Contains(files["pre-commit"], "exit \"$status\"") {
		t.Error("blocking pre-commit must exit with the command's status")
	}
	if !strings.Contains(files["post-commit"], "|| :") {
		t.Error("non-blocking post-commit must ignore the command's failure")
	}
	if !strings.Contains(files["pre-push"], "</dev/null") {
		t.Error("pre-push must read from /dev/null so later code keeps the push data")
	}
	if strings.Contains(files["pre-commit"], "</dev/null") {
		t.Error("pre-commit must not redirect stdin")
	}
}

func TestRemoveDeletesFileWhenOnlyShebangRemains(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir, Action{Hook: "post-commit", Command: "lt ci"}); err != nil {
		t.Fatal(err)
	}
	removed, err := Remove(dir, "post-commit")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if !removed {
		t.Fatal("Remove: removed = false, want true")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "post-commit")); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("hook file still exists after Remove")
	}
}

func TestRemoveKeepsOtherContent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "pre-commit", "#!/bin/sh\n"+wantBlock("pre-commit", "lt old", true)+"echo kept\n")
	removed, err := Remove(dir, "pre-commit")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if !removed {
		t.Fatal("Remove: removed = false, want true")
	}
	if got := readFile(t, dir, "pre-commit"); got != "#!/bin/sh\necho kept\n" {
		t.Errorf("hook file = %q, want %q", got, "#!/bin/sh\necho kept\n")
	}
}

func TestRemoveWithoutBlock(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "pre-commit", "#!/bin/sh\necho hi\n")
	removed, err := Remove(dir, "pre-commit")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed {
		t.Error("Remove: removed = true, want false")
	}
	if got := readFile(t, dir, "pre-commit"); got != "#!/bin/sh\necho hi\n" {
		t.Errorf("file changed: %q", got)
	}
	removed, err = Remove(dir, "post-commit") // missing file
	if err != nil || removed {
		t.Errorf("Remove on missing file = (%v, %v), want (false, nil)", removed, err)
	}
	if _, err := Remove(dir, "applypatch"); err == nil {
		t.Error("Remove with unknown hook: want error")
	}
}

func TestListRoundTrip(t *testing.T) {
	dir := t.TempDir()
	installed := []Action{
		{Hook: "pre-commit", Command: `lt ci "a b"`, Blocking: true},
		{Hook: "post-commit", Command: "lt ci", Blocking: false},
		{Hook: "pre-push", Command: "lt ci --all", Blocking: true},
	}
	for _, a := range installed {
		if err := Install(dir, a); err != nil {
			t.Fatal(err)
		}
	}
	got, err := List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !reflect.DeepEqual(got, installed) {
		t.Errorf("List = %#v, want %#v", got, installed)
	}
}

func TestListSkipsForeignHooks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "post-commit", "#!/bin/sh\necho foreign\n")
	writeFile(t, dir, "pre-push", "# >>> lt >>>\n# broken block\n# <<< lt <<<\n")
	got, err := List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("List = %#v, want empty", got)
	}
	if err := Install(dir, Action{Hook: "pre-commit", Command: "lt ci", Blocking: false}); err != nil {
		t.Fatal(err)
	}
	got, err = List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []Action{{Hook: "pre-commit", Command: "lt ci", Blocking: false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("List = %#v, want %#v", got, want)
	}
}

func TestHooksDir(t *testing.T) {
	t.Run("relative path is joined with the repo", func(t *testing.T) {
		old := gitRun
		t.Cleanup(func() { gitRun = old })
		gitRun = func(_ context.Context, dir string, args ...string) ([]byte, error) {
			if !reflect.DeepEqual(args, []string{"rev-parse", "--git-path", "hooks"}) {
				t.Errorf("git args = %v", args)
			}
			if dir != "repo" {
				t.Errorf("git ran in %q, want repo", dir)
			}
			return []byte(".git/hooks\n"), nil
		}
		got, err := HooksDir(context.Background(), "repo")
		if err != nil {
			t.Fatalf("HooksDir: %v", err)
		}
		if want := filepath.Join("repo", ".git/hooks"); got != want {
			t.Errorf("HooksDir = %q, want %q", got, want)
		}
	})
	t.Run("absolute path is kept", func(t *testing.T) {
		old := gitRun
		t.Cleanup(func() { gitRun = old })
		want := filepath.Join(t.TempDir(), "custom")
		gitRun = func(context.Context, string, ...string) ([]byte, error) {
			return []byte(want + "\n"), nil
		}
		got, err := HooksDir(context.Background(), "repo")
		if err != nil {
			t.Fatalf("HooksDir: %v", err)
		}
		if got != want {
			t.Errorf("HooksDir = %q, want %q", got, want)
		}
	})
	t.Run("git failure", func(t *testing.T) {
		old := gitRun
		t.Cleanup(func() { gitRun = old })
		gitRun = func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("boom")
		}
		if _, err := HooksDir(context.Background(), "repo"); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("HooksDir error = %v, want a wrap of boom", err)
		}
	})
}

// TestRealGitCommitRunsInstalledPostCommitHook runs a real git commit with an
// installed post-commit hook and a fake lt on PATH. It skips only when git or
// sh cannot work here; it never skips merely because of the OS.
func TestRealGitCommitRunsInstalledPostCommitHook(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not available")
	}
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	bin := filepath.Join(tmp, "bin")
	logFile := filepath.Join(tmp, "lt.log")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeLt := "#!/bin/sh\necho \"LT_HOOK=$LT_HOOK $*\" >> '" + logFile + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "lt"), []byte(fakeLt), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Keep git away from the real user's configuration and from any
	// repository of the process that runs the tests: drop GIT_DIR and
	// friends so each command resolves the repository at repo alone.
	var env []string
	for _, kv := range os.Environ() {
		switch strings.SplitN(kv, "=", 2)[0] {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR":
		default:
			env = append(env, kv)
		}
	}
	env = append(env,
		"GIT_CONFIG_GLOBAL="+filepath.Join(tmp, "global.gitconfig"),
		"GIT_CONFIG_SYSTEM="+filepath.Join(tmp, "system.gitconfig"),
		"HOME="+tmp,
	)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			var execErr *exec.Error
			if errors.As(err, &execErr) {
				t.Skipf("git cannot run here: %v", err)
			}
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "lt@example.com")
	run("config", "user.name", "L T")

	hooksDir, err := HooksDir(context.Background(), repo)
	if err != nil {
		t.Fatalf("HooksDir: %v", err)
	}
	if err := Install(hooksDir, Action{Hook: "post-commit", Command: "lt marker", Blocking: false}); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "f.txt")
	run("commit", "-q", "-m", "first")

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("fake lt never ran: %v", err)
	}
	if got := string(data); got != "LT_HOOK=1 marker\n" {
		t.Errorf("lt log = %q, want %q", got, "LT_HOOK=1 marker\n")
	}
}

func TestInstallCreatesTheHooksFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hooks")
	if err := Install(dir, Action{Hook: "pre-commit", Command: "lt ci check"}); err != nil {
		t.Fatal(err)
	}
	if got, err := List(dir); err != nil || len(got) != 1 {
		t.Fatalf("List = %v, %v; want the installed hook", got, err)
	}
}
