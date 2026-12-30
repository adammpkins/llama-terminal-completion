package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ignoredRepo makes a folder with files, some of them ignored. With git it is a
// repository in which "kept.log" is tracked although *.log is ignored.
func ignoredRepo(t *testing.T, withGit bool) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		".gitignore":          "*.log\n!wanted.log\n/generated/\n",
		"main.go":             "needle\n",
		"noise.log":           "needle\n",
		"wanted.log":          "needle\n",
		"kept.log":            "needle\n",
		"generated/deep/a.go": "needle\n",
		"sub/.gitignore":      "local.txt\n",
		"sub/local.txt":       "needle\n",
		"sub/other.txt":       "needle\n",
		"sub/generated/b.go":  "needle\n",
		"local.txt":           "needle\n",
		"ümläut dir/x.log":    "needle\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !withGit {
		return dir
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-f", "kept.log")
	return dir
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// searchBoth runs grep and glob over the same folder and returns the files that
// each of them found.
func searchBoth(t *testing.T, dir, path string, extra map[string]any) (grep, glob string) {
	t.Helper()
	ws := &Workspace{Root: dir}
	run := func(tool Tool, args map[string]any) string {
		for k, v := range extra {
			args[k] = v
		}
		if path != "" {
			args["path"] = path
		}
		raw, _ := json.Marshal(args)
		out, err := tool.Execute(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	grep = run(&grepTool{ws}, map[string]any{"pattern": "needle"})
	glob = run(&globTool{ws}, map[string]any{"pattern": "**/*"})
	return grep, glob
}

func checkFound(t *testing.T, tool, out string, want, not []string) {
	t.Helper()
	lines := "\n" + out + "\n"
	has := func(f string) bool {
		return strings.Contains(lines, "\n"+f+"\n") || strings.Contains(lines, "\n"+f+":1:")
	}
	for _, f := range want {
		if !has(f) {
			t.Errorf("%s: %s is missing in\n%s", tool, f, out)
		}
	}
	for _, f := range not {
		if has(f) {
			t.Errorf("%s: %s should not be in\n%s", tool, f, out)
		}
	}
}

func TestSearchSkipsIgnoredFiles(t *testing.T) {
	seen := []string{"main.go", "wanted.log", "kept.log", "sub/other.txt", "sub/generated/b.go", "local.txt"}
	hidden := []string{"noise.log", "generated/deep/a.go", "sub/local.txt", "ümläut dir/x.log"}
	all := append(append([]string{}, seen...), hidden...)

	t.Run("in a repository", func(t *testing.T) {
		dir := ignoredRepo(t, true)
		grep, glob := searchBoth(t, dir, "", nil)
		checkFound(t, "grep", grep, seen, hidden)
		checkFound(t, "glob", glob, seen, hidden)
	})
	t.Run("asked for", func(t *testing.T) {
		dir := ignoredRepo(t, true)
		grep, glob := searchBoth(t, dir, "", map[string]any{"include_ignored": true})
		checkFound(t, "grep", grep, all, nil)
		checkFound(t, "glob", glob, all, nil)
	})
	t.Run("without a repository", func(t *testing.T) {
		dir := ignoredRepo(t, false)
		grep, glob := searchBoth(t, dir, "", nil)
		checkFound(t, "grep", grep, all, nil)
		checkFound(t, "glob", glob, all, nil)
	})
	t.Run("from a subfolder", func(t *testing.T) {
		dir := ignoredRepo(t, true)
		grep, glob := searchBoth(t, dir, "sub", nil)
		checkFound(t, "grep", grep, []string{"other.txt", "generated/b.go"}, []string{"local.txt"})
		checkFound(t, "glob", glob, []string{"other.txt", "generated/b.go"}, []string{"local.txt"})
	})
	t.Run("an ignored folder that is named", func(t *testing.T) {
		dir := ignoredRepo(t, true)
		for _, path := range []string{"generated", "generated/deep"} {
			grep, glob := searchBoth(t, dir, path, nil)
			want := []string{strings.TrimPrefix("generated/deep/a.go", path+"/")}
			checkFound(t, "grep "+path, grep, want, nil)
			checkFound(t, "glob "+path, glob, want, nil)
		}
	})
	t.Run("an ignored file that is named", func(t *testing.T) {
		dir := ignoredRepo(t, true)
		out, err := (&grepTool{&Workspace{Root: dir}}).Execute(context.Background(), json.RawMessage(`{"pattern":"needle","path":"noise.log"}`))
		if err != nil || !strings.Contains(out, "noise.log:1:") {
			t.Errorf("got %q, %v", out, err)
		}
	})
}

// A search that finds nothing says that ignored files were left out, so that the
// model can ask for them.
func TestSearchSaysThatIgnoredFilesWereSkipped(t *testing.T) {
	dir := ignoredRepo(t, true)
	ws := &Workspace{Root: dir}
	for _, c := range []struct {
		tool Tool
		args string
		want bool
	}{
		{&grepTool{ws}, `{"pattern":"nowhere at all"}`, true},
		{&globTool{ws}, `{"pattern":"**/noise.log"}`, true},
		{&grepTool{ws}, `{"pattern":"nowhere at all","include_ignored":true}`, false},
	} {
		out, err := c.tool.Execute(context.Background(), json.RawMessage(c.args))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out, "(no matches") || strings.Contains(out, "include_ignored") != c.want {
			t.Errorf("%s %s: got %q", c.tool.Name(), c.args, out)
		}
	}
}

// The repository's own configuration must neither start a program nor point git
// at another folder.
func TestSearchTrustsNoRepositoryConfig(t *testing.T) {
	dir := ignoredRepo(t, true)
	mark := filepath.Join(t.TempDir(), "ran")
	gitIn(t, dir, "config", "core.fsmonitor", "touch '"+filepath.ToSlash(mark)+"'; false")
	grep, _ := searchBoth(t, dir, "", nil)
	checkFound(t, "grep", grep, []string{"main.go"}, []string{"noise.log"})
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program from the repository's configuration ran")
	}

	gitIn(t, dir, "config", "core.worktree", filepath.ToSlash(t.TempDir()))
	grep, _ = searchBoth(t, dir, "", nil)
	checkFound(t, "grep", grep, []string{"main.go", "noise.log"}, nil)
}
