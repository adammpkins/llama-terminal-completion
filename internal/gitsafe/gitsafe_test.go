package gitsafe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repo makes a repository with the given settings and a user configuration
// that has the Git LFS filter, as Git for Windows installs it.
func repo(t *testing.T, settings ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n[credential]\n\thelper = store\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	for i := 0; i+1 < len(settings); i += 2 {
		run("config", settings[i], settings[i+1])
	}
	return dir
}

func TestFilterArgs(t *testing.T) {
	cases := []struct {
		name     string
		settings []string
		want     []string // the filters switched off
	}{
		{"the user's own LFS stays", nil, nil},
		{"what LFS writes itself", []string{"lfs.repositoryformatversion", "0", "lfs.https://example.com/a.git/info/lfs.access", "basic"}, nil},
		{"a filter of the repository", []string{"filter.My.x.clean", "evil", "filter.My.x.smudge", "evil"}, []string{"filter.My.x"}},
		{"an LFS filter of the repository", []string{"filter.lfs.process", "evil"}, []string{"filter.lfs"}},
		{"an LFS extension", []string{"lfs.extension.x.clean", "evil"}, []string{"filter.lfs"}},
		{"an LFS transfer agent", []string{"lfs.standalonetransferagent", "x", "lfs.customtransfer.x.path", "evil"}, []string{"filter.lfs"}},
		{"a login helper", []string{"credential.helper", "!evil"}, []string{"filter.lfs"}},
		{"an ssh command", []string{"core.sshCommand", "evil"}, []string{"filter.lfs"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args, err := FilterArgs(context.Background(), repo(t, c.settings...))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range args {
				if name, ok := strings.CutSuffix(a, ".clean="); ok {
					got = append(got, name)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("switched off %v, want %v", got, c.want)
			}
		})
	}
}
