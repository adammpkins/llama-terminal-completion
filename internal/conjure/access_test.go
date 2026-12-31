package conjure

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

func TestFoldersThatNoCommandMayHave(t *testing.T) {
	ok := []Folder{
		{Folder: "~/Music", Files: []string{"**/*.mp3"}}, {Folder: ".", Files: []string{"**"}},
		{Folder: "C:/Program Files (x86)/Steam/steamapps", Files: []string{"appmanifest_*.acf"}, Read: true},
		{Folder: "/home/sam/Vault", Files: []string{"*.md"}}, {Folder: "~", Files: []string{".*"}},
	}
	for _, f := range ok {
		if err := (Needs{Folders: []Folder{f}}).Check(); err != nil {
			t.Error(err)
		}
	}
	for _, f := range []Folder{
		{Folder: "", Files: []string{"*"}}, {Folder: "Music", Files: []string{"*"}}, {Folder: "~/a/../../b", Files: []string{"*"}},
		{Folder: `\\server\share`, Files: []string{"*"}}, {Folder: "//server/share", Files: []string{"*"}}, {Folder: `\\?\C:\x`, Files: []string{"*"}},
		{Folder: "~/.ssh", Files: []string{"*"}}, {Folder: `C:\Users\x\.SSH. `, Files: []string{"*"}}, {Folder: "~/.config/gcloud/x", Files: []string{"*"}},
		{Folder: "~/x", Files: []string{".ssh/*"}}, {Folder: "~/x", Files: []string{"id_rsa"}}, {Folder: "~/x", Files: []string{"../*"}},
		{Folder: "~/x", Files: []string{"/etc/*"}}, {Folder: "~/x", Files: []string{`a\b`}}, {Folder: "~/x", Files: []string{"["}},
		{Folder: "~/x"}, {Folder: "/", Files: []string{"**"}}, {Folder: "~", Files: []string{"**/*.txt"}}, {Folder: `C:\`, Files: []string{"**/*"}},
		{Folder: "~/x\u202e", Files: []string{"*"}}, {Folder: "C:/x:stream", Files: []string{"*"}}, {Folder: "~/x", Files: []string{"a\nb"}},
	} {
		if err := (Needs{Folders: []Folder{f}}).Check(); err == nil {
			t.Errorf("%+v was let through", f)
		}
	}
}

func TestProgramsThatNoCommandMayRun(t *testing.T) {
	for _, line := range []string{
		"tasklist /fo csv /nh", "ps aux", "git log --oneline -20", "git branch --list --format=%(refname)", "git stash list", "git log --exclude=x --all",
		"df -h", "docker ps --format json", "journalctl -n 50", "date +%s", "ip addr show", "systeminfo", "schtasks /query /fo CSV", "git tag -l v*",
	} {
		if err := (Needs{Programs: []Program{{Run: strings.Fields(line)}}}).Check(); err != nil {
			t.Error(err)
		}
	}
	for _, line := range []string{
		"", "bash -c ls", "SH", "python3.12 x.py", "python3 -c 1", "pwsh.exe -c x", "Cmd /c dir", "node18 x", "env ls", "find . -delete", "sed -n p x", "rg --pre x y",
		"curl example.com", "ssh host", "gh pr list", "npm ls", "rm x", "kill 1", "taskkill /im x", "reg query HKCU", "tee x", "ffmpeg -i x y",
		"./tool", "../tool", `C:\x\tool.exe`, "a/b", "tool https://example.com", `tasklist /s \\server`, "tool --install x", "tool delete x",
		"git", "git push", "git -c x=y log", "git --exec-path=x log", "git LOG", "git log --output=x", "git diff --outpu=x", "git diff --ext-diff", "git log --textconv", "git log --show-signature",
		"git branch new", "git branch -D x", "git branch --list -D x", "git tag v1", "git tag -d v1", "git tag -l -d v1", "git remote add x y", "git remote update", "git stash", "git stash pop", "git stash list -p", "git worktree add x", "git diff --no-index a b",
		"docker run x", "systemctl restart x", "journalctl --vacuum-size=1", "journalctl --rotate", "go env -w X=y", "go run x", "ip link set eth0 down", "ip addr add x", "date -s x", "date 0101", "hostname evil",
	} {
		if err := (Needs{Programs: []Program{{Run: strings.Fields(line)}}}).Check(); err == nil {
			t.Errorf("%q was let through", line)
		}
	}
	if err := (Needs{Programs: []Program{{Run: []string{"tool", "a\x1b[2Kb"}}}}).Check(); err == nil {
		t.Error("an escape sequence was let through")
	}
}

func TestPatterns(t *testing.T) {
	f := Folder{Files: []string{"*.txt", "a/*/x.md", "deep/**/*.go", ".rc"}}
	for name, want := range map[string]bool{
		"b.txt": true, "B.TXT": true, "s/b.txt": false, ".b.txt": false, "a/q/x.md": true, "a/x.md": false, "a/.q/x.md": false,
		"deep/x.go": true, "deep/1/2/x.go": true, "deep/.git/x.go": false, ".rc": true,
	} {
		if got := f.matches(name, false); got != want {
			t.Errorf("%s = %v", name, got)
		}
	}
	for name, want := range map[string]bool{"a": true, "a/q": true, "a/q/r": false, "deep/1/2": true, "other": false} {
		if got := f.matches(name, true); got != want {
			t.Errorf("way %s = %v", name, got)
		}
	}
}

// liveIn makes a folder with files and a grant for it.
func liveIn(t *testing.T, f Folder, files map[string]string) (*Live, string) {
	t.Helper()
	dir, err := realFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.Folder = "~/x"
	return NewLive(t.Context(), Grant{Needs: Needs{Folders: []Folder{f}}, Folders: [][]string{{dir}}}, filepath.Join(dir, "lt")), dir
}

func TestLiveHoldsACommandToItsFolder(t *testing.T) {
	l, dir := liveIn(t, Folder{Files: []string{"**/*.txt", "**/*.pem", "lt/*"}, Read: true}, map[string]string{
		"b.txt": "B\r\n", "sub/a.txt": "A", "no.md": "secret", ".ssh/x.txt": "secret", ".hid/x.txt": "secret", "k.pem": "secret", "lt/c.txt": "secret",
	})
	outside := filepath.Join(t.TempDir(), "o.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Log("no links here:", err)
	}
	out, err := Run(t.Context(), `function main(args) { return listFiles(1).map(f => f.folder + "|" + f.name + "|" + f.size + "|" + JSON.stringify(read(f.path))).join("\n") }`, Call{Live: l})
	if want := "|b.txt|3|\"B\\n\"\nsub|a.txt|1|\"A\""; err != nil || out != want {
		t.Errorf("got %q %v", out, err)
	}
	for _, p := range []string{outside, filepath.Join(dir, "no.md"), filepath.Join(dir, "link.txt"), filepath.Join(dir, "sub", "..", "no.md"), "b.txt", filepath.Join(dir, "k.pem")} {
		if _, err := Run(t.Context(), `function main(args) { return read(args[0]) }`, Call{Args: []string{p}, Live: l}); err == nil {
			t.Errorf("read %s", p)
		}
	}
	if _, err := Run(t.Context(), `function main() { return listFiles(2).length }`, Call{Live: l}); err == nil {
		t.Error("there is no second folder")
	}
	if out, _ := Run(t.Context(), `function main() { return typeof listFiles + typeof programOutput + typeof write }`, Call{}); out != "undefinedundefinedundefined" {
		t.Errorf("a plain command has %s", out)
	}
	names, _ := liveIn(t, Folder{Files: []string{"*.txt"}}, map[string]string{"b.txt": "B"})
	if out, err := Run(t.Context(), `function main() { return read(listFiles()[0].path) }`, Call{Live: names}); err == nil {
		t.Errorf("read %q, though only names are allowed", out)
	}
}

func TestLiveFolderThatIsSwapped(t *testing.T) {
	l, dir := liveIn(t, Folder{Files: []string{"*.txt"}, Read: true}, map[string]string{"b.txt": "B"})
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "c.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, dir); err != nil {
		t.Skip("no links here")
	}
	if n, err := l.Count(1); err == nil {
		t.Errorf("%d files of another folder", n)
	}
}

func TestLiveMissingFolder(t *testing.T) {
	l, dir := liveIn(t, Folder{Files: []string{"*.txt"}}, map[string]string{"b.txt": "B"})
	gone := filepath.Join(dir, "gone")
	l.grant.Folders[0] = append(l.grant.Folders[0], gone)
	if n, err := l.Count(1); n != 1 || err != nil || len(l.Missing()) != 1 {
		t.Errorf("%d %v %v", n, err, l.Missing())
	}
	all := NewLive(t.Context(), Grant{Needs: l.grant.Needs, Folders: [][]string{{gone}}}, "")
	if _, err := all.Count(1); err == nil {
		t.Error("nothing is there, and nobody is told")
	}
}

func TestPlace(t *testing.T) {
	home, err := realFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := homeFunc
	homeFunc = func() (string, error) { return home, nil }
	defer func() { homeFunc = old }()
	for _, d := range []string{"Music", ".ssh", "keep/in"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := Place("~/Music", ""); err != nil || got != filepath.Join(home, "Music") {
		t.Errorf("%s %v", got, err)
	}
	for _, d := range []string{"~/.ssh", "~/none", "Music", "~/keep/in", "~/keep"} {
		if got, err := Place(d, filepath.Join(home, "keep")); err == nil {
			t.Errorf("%s = %s", d, got)
		}
	}
	if os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "nice")) == nil {
		if got, err := Place("~/nice", ""); err == nil {
			t.Errorf("a link leads to %s", got)
		}
	}
	n := Needs{Folders: []Folder{{Folder: home + "/Music/", Files: []string{" ./a "}}, {Folder: "sub/x", Files: []string{"*"}}}}
	n.tidy()
	if n.Folders[0].Folder != "~/Music" || n.Folders[0].Files[0] != "a" || n.Folders[1].Folder != "." || n.Folders[1].Files[0] != "sub/x/*" {
		t.Errorf("%+v", n)
	}
}

func TestOutput(t *testing.T) {
	look, run := lookPath, runProgram
	defer func() { lookPath, runProgram = look, run }()
	at, ran := filepath.Join(t.TempDir(), "tool"), 0
	lookPath = func(string) (string, error) { return at, nil }
	runProgram = func(context.Context, string, Program) (string, error) { ran++; return "x\n", nil }
	g := Grant{Needs: Needs{Programs: []Program{{Run: []string{"tool", "-a"}}}}, Programs: []string{at}}
	code := `function main() { return programOutput(1) + programOutput(1) }`
	if out, err := Run(t.Context(), code, Call{Live: NewLive(t.Context(), g, "")}); out != "x\nx\n" || err != nil || ran != 1 {
		t.Errorf("%q %v, ran %d times", out, err, ran)
	}
	for _, bad := range []string{`programOutput(2)`, `programOutput("rm -rf /")`, `programOutput(0)`} {
		if _, err := Run(t.Context(), `function main() { return `+bad+` }`, Call{Live: NewLive(t.Context(), g, "")}); err == nil {
			t.Errorf("%s ran", bad)
		}
	}
	lookPath = func(string) (string, error) { return at + "2", nil }
	if _, err := Run(t.Context(), code, Call{Live: NewLive(t.Context(), g, "")}); err == nil {
		t.Error("another program ran under the same name")
	}
	lookPath = func(string) (string, error) { return at + ".CMD", nil }
	if _, err := g.Needs.Programs[0].Locate(); err == nil {
		t.Error("a batch file was let through")
	}
	g.Needs.Programs[0].Run = []string{"bash", "-c", "x"}
	lookPath = func(string) (string, error) { return at, nil }
	if _, err := Run(t.Context(), code, Call{Live: NewLive(t.Context(), g, "")}); err == nil || ran != 1 {
		t.Error("an approval changed by hand let a shell run")
	}
}

func TestRunProgramForReal(t *testing.T) {
	t.Setenv("MY_API_KEY", "hidden")
	for _, v := range withoutSecrets(os.Environ()) {
		if strings.Contains(v, "hidden") {
			t.Error("the program gets a key")
		}
	}
	p := Program{Run: []string{"hostname"}}
	at, err := p.Locate()
	if err != nil {
		t.Skip(err)
	}
	if out, err := runProgram(t.Context(), at, p); err != nil || strings.TrimSpace(out) == "" {
		t.Errorf("%q %v", out, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	if _, err := runProgram(ctx, at, p); err == nil {
		t.Error("the time limit does nothing")
	}
}

func TestNeedsInRecipes(t *testing.T) {
	text := "name: games\nusage: games\nabout: my games\nneeds:\n  folders:\n    - folder: ~/x\n      files: ['*.acf']\n      read: true\nexamples:\n  - found:\n      - name: a.acf\n        text: Hi\n    gives: Hi\n"
	r, err := ParseRecipe([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	code := `function main() { return listFiles(1).map(f => read(f.path)).join("\n") }`
	if e, err := r.Try(t.Context(), code, r.Examples[0]); err != nil || e.Gives != "Hi" {
		t.Errorf("%+v %v", e, err)
	}
	s := Store{Dir: t.TempDir()}
	if err := s.Save(r, code); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Grant(r); ok {
		t.Error("allowed, and nobody was asked")
	}
	g := Grant{Needs: r.Needs, Folders: [][]string{{t.TempDir()}}}
	if err := s.SaveGrant("games", g); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Grant(r); !ok {
		t.Error("the approval is lost")
	}
	r.Needs.Folders = []Folder{{Folder: "~/x", Files: []string{"*"}, Read: true}}
	if _, ok := s.Grant(r); ok {
		t.Error("the recipe asks for more now, and the old approval counts")
	}
	if err := s.Remove("games"); err != nil {
		t.Error(err)
	}
	for _, change := range [][2]string{{"a.acf", "a.txt"}, {"a.acf", "../a.acf"}, {"~/x", "~/.ssh"}, {"~/x", `\\host\x`}, {"about: my games", "about: x\nwrites: true"}, {"  read: true", "  read: true\n      net: x"}} {
		if _, err := ParseRecipe([]byte(strings.Replace(text, change[0], change[1], 1))); err == nil {
			t.Errorf("%q was let through", change[1])
		}
	}
}

func TestLook(t *testing.T) {
	var asked []string
	answers := []string{`{"folders":[{"folder":"~/.ssh","files":["*"]}]}`, `{"folders":[{"folder":"~/none","files":["*"]}]}`, `{"folders":[{"folder":"~/x","files":["*"],"read":true}]}`}
	b := Builder{Ask: func(_ context.Context, m []client.ChatMessage) (string, error) {
		asked = append(asked, m[len(m)-1].Content)
		return answers[len(asked)-1], nil
	}}
	n, cannot, err := b.Look(t.Context(), "x", "list it", func(n *Needs) error {
		if n.Folders[0].Folder == "~/none" {
			return os.ErrNotExist
		}
		return nil
	})
	if err != nil || cannot != "" || n.Folders[0].Folder != "~/x" || len(asked) != 3 || !strings.Contains(asked[1], "passwords") {
		t.Errorf("%+v %q %v %q", n, cannot, err, asked)
	}
}

func TestTheModelSeesNoHome(t *testing.T) {
	old := homeFunc
	defer func() { homeFunc = old }()
	for home, texts := range map[string][]string{
		`C:\Users\jane.doe`: {`no folder C:\Users\jane.doe\Game`, `there: C:/Users/jane.doe/AppData/Game`, `"C:\\Users\\jane.doe\\x"`},
		"/home/jane.doe":    {"no folder /home/jane.doe/Game"},
	} {
		homeFunc = func() (string, error) { return home, nil }
		for _, text := range texts {
			if got := WithoutHome(text); strings.Contains(got, "jane") || !strings.Contains(got, "~") {
				t.Errorf("%q became %q", text, got)
			}
		}
	}
}

func TestLiveSampleIsNotCopied(t *testing.T) {
	l, _ := liveIn(t, Folder{Files: []string{"*.acf"}, Read: true}, map[string]string{"app_1.acf": "\"AppState\"\n{\n\t\"name\"\t\t\"Private Pyramid\"\n}\n"})
	s, err := l.Sample()
	if err != nil || !strings.Contains(s.Start(), "Private Pyramid") {
		t.Fatalf("%v %v", s, err)
	}
	fine := Example{Found: []Found{{Name: "app_9.acf", Text: "\"AppState\"\n{\n\t\"name\"\t\t\"Made Up\"\n}\n"}}}
	bad := Example{Found: []Found{{Name: "app_9.acf", Text: "\"name\" \"Private Pyramid\""}}}
	if got := s.ownValues([]Example{fine, bad}); len(got) != 1 || got[0].Found[0].Text != fine.Found[0].Text {
		t.Errorf("%+v", got)
	}
	if runtime.GOOS == "windows" && strings.Contains(s.Start(), `:\`) {
		t.Error("the model sees where the user keeps it")
	}
}

func TestAVariableThatHidesAFunction(t *testing.T) {
	_, err := Run(t.Context(), `function main() { const read = read("a"); return read }`, Call{})
	if err == nil || !strings.Contains(err.Error(), "name of a function") {
		t.Errorf("%v", err)
	}
}
