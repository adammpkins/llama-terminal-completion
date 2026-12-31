package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

type conjureWorld struct {
	asked []string // the last message of every request to the model
	exit  int
	list  []string // what the package manager was asked for
	kind  string   // of the wish, or "" for one that only prints
}

// conjureSetup gives lt a user who types the given lines and a model that gives
// the given answers. No program runs and no server is asked.
func conjureSetup(t *testing.T, typed string, model ...string) *conjureWorld {
	t.Helper()
	w := &conjureWorld{exit: -1}
	in, term, progs, finder, ask, exit, dir, c, reg := conjureIn, conjureTerminal, conjurePrograms, conjureFinder, conjureAsk, conjureExit, conversationsConfigDirFunc, cfg, conjureRegistry
	shown, console, open, sample := conjureShown, conjureConsole, conjureConsoleOpen, conjureSamplePath
	t.Cleanup(func() { conjureConsole, conjureConsoleOpen, conjureSamplePath = console, open, sample })
	t.Cleanup(func() { conjureShown = shown })
	t.Cleanup(func() {
		conjureIn, conjureTerminal, conjurePrograms, conjureFinder, conjureAsk, conjureExit, conversationsConfigDirFunc, cfg, conjureRegistry = in, term, progs, finder, ask, exit, dir, c, reg
	})
	tmp := t.TempDir()
	cfg = &config.Config{Model: "test"}
	conversationsConfigDirFunc = func() (string, error) { return tmp, nil }
	conjureIn = bufio.NewReader(strings.NewReader(typed))
	conjureTerminal = func() bool { return true }
	conjureShown = func() bool { return true }
	conjurePrograms = func() []string { return []string{"git", "jq", "docker"} }
	conjureExit = func(code int) { w.exit = code }
	conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{}, false }
	conjureFinder = conjure.Finder{
		Look: func(p string) bool { return p == "brew" },
		Exec: func(_ context.Context, _ string, args ...string) (string, error) {
			if args[0] == "which-formula" {
				return "", errors.New("unknown command")
			}
			name := args[len(args)-1]
			w.list = append(w.list, name)
			if name == "slugify" {
				return `{"formulae":[{"name":"slugify","desc":"Makes slugs","tap":"homebrew/core"}]}`, nil
			}
			return "", errors.New("not found")
		},
	}
	var mu sync.Mutex
	conjureAsk = func(_ context.Context, m []client.ChatMessage) (string, error) {
		if strings.Contains(m[0].Content, "PRINT or OUTSIDE") {
			return cmp.Or(w.kind, "PRINT"), nil
		}
		if strings.Contains(m[0].Content, "YES or NO") {
			return "YES", nil
		}
		mu.Lock()
		defer mu.Unlock()
		w.asked = append(w.asked, m[len(m)-1].Content)
		if len(model) == 0 {
			t.Error("the model was asked too often")
			return "", errors.New("no answer")
		}
		a := model[0]
		model = model[1:]
		return a, nil
	}
	return w
}

// conjureOutput runs f and returns what it wrote.
func conjureOutput(t *testing.T, f func() error) (stdout, stderr string, err error) {
	t.Helper()
	o, e := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = o, e }()
	files := [2]*os.File{}
	for i := range files {
		var ferr error
		if files[i], ferr = os.CreateTemp(t.TempDir(), "out"); ferr != nil {
			t.Fatal(ferr)
		}
	}
	os.Stdout, os.Stderr = files[0], files[1]
	err = f()
	var text [2]string
	for i, file := range files {
		_, _ = file.Seek(0, io.SeekStart)
		b, _ := io.ReadAll(file)
		_ = file.Close()
		text[i] = string(b)
	}
	return text[0], text[1], err
}

const (
	shoutPlan  = "```json\n{\"usage\":\"shout [file]\",\"about\":\"Makes text upper case.\",\"existing\":[],\"uses\":[{\"args\":[\"a b.txt\"],\"files\":{\"a b.txt\":\"hi\"}},{\"stdin\":\"ho\"}]}\n```"
	shoutCode  = "```js\nfunction main(args, stdin) { return (args.length ? read(args[0]) : stdin).toUpperCase() }\n```"
	shoutCode2 = "```js\nfunction main(args, stdin) { return (args.length ? read(args[0]) : stdin).toUpperCase() + '!' }\n```"
)

func newShout(t *testing.T, args ...string) (string, error) {
	t.Helper()
	_, text, err := conjureOutput(t, func() error {
		_, err := conjureNew(context.Background(), "shout", strings.Join(args, " "))
		return err
	})
	return text, err
}

func TestConjureNew(t *testing.T) {
	w := conjureSetup(t, "make it loud\ny\n", shoutPlan, shoutCode, shoutCode)
	text, err := newShout(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"What should shout do?", `shout "a b.txt"`, "a b.txt | hi", "gives  | HI", "input  | ho", "gives  | HO", "Saved."} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	if !strings.Contains(w.asked[0], "make it loud") {
		t.Errorf("the wish did not reach the model: %q", w.asked[0])
	}
	r, _, err := conjureStore().Load("shout")
	if err != nil || len(r.Examples) != 2 || r.Examples[0].Gives != "HI" {
		t.Errorf("%+v %v", r, err)
	}

	// It runs without the model and reads only what the user names.
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("in.txt", []byte("some text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := conjureOutput(t, func() error { return conjureRun("shout", []string{"in.txt"}, false) })
	if err != nil || out != "SOME TEXT\n" || w.exit != -1 {
		t.Errorf("%q %v exit %d", out, err, w.exit)
	}
	out, text, err = conjureOutput(t, func() error { return conjureRun("shout", []string{"gone.txt"}, false) })
	if err != nil || out != "" || w.exit != 1 || !strings.Contains(text, "there is no file gone.txt\nusage: shout [file]") {
		t.Errorf("%q %q %v exit %d", out, text, err, w.exit)
	}
	if _, err := newShout(t, "x"); err == nil || !strings.Contains(err.Error(), "already have") {
		t.Errorf("made twice: %v", err)
	}
}

func TestConjureReadOnlyNamedFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, f := range []string{"a", "secret"} {
		if err := os.WriteFile(f, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	abs, _ := filepath.Abs("secret")
	read := conjureRead([]string{"a", "--in=a", "sub/../a"})
	if s, err := read("a"); err != nil || s != "a" {
		t.Errorf("%q %v", s, err)
	}
	for _, n := range []string{"secret", "./secret", abs, "", "."} {
		if s, err := read(n); err == nil {
			t.Errorf("read %q: %q", n, s)
		}
	}
	if _, err := conjureRead([]string{"."})("."); err == nil {
		t.Error("read a folder")
	}
}

func TestConjureTakesInput(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("f", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"x": ""}
	either := []conjure.Example{{Stdin: "a"}, {Args: []string{"x"}, Files: files}}
	words := []conjure.Example{{Args: []string{"5"}, Stdin: "a"}}
	both := []conjure.Example{{Args: []string{"x"}, Files: files, Stdin: "a"}}
	for _, tc := range []struct {
		examples []conjure.Example
		args     string
		want     bool
	}{
		{either, "", true}, {either, "gone.txt", false}, {words, "word 2", true}, {either, "f", false}, {either, "f -", true},
		{both, "f", true}, {nil, "2026-01-01 3", false}, {nil, "", true},
	} {
		if got := conjureTakesInput(conjure.Recipe{Examples: tc.examples}, strings.Fields(tc.args)); got != tc.want {
			t.Errorf("%q with %+v: %v", tc.args, tc.examples, got)
		}
	}
}

func TestConjureCorrections(t *testing.T) {
	// The first result is wrong; then something about all of them.
	w := conjureSetup(t, "1\nHI!\nt\nalways end with !\ny\n", shoutPlan, shoutCode, shoutCode, shoutCode2, shoutCode2)
	if _, err := newShout(t, "loud"); err != nil {
		t.Fatal(err)
	}
	if len(w.asked) != 5 || !strings.Contains(w.asked[3], `not "HI!"`) || !strings.Contains(w.asked[4], "always end with !") {
		t.Errorf("asked %q", w.asked)
	}
	r, _, _ := conjureStore().Load("shout")
	if len(r.Examples) != 2 || r.Examples[0].Gives != "HI!" || r.Examples[1].Gives != "HO!" || !strings.Contains(r.About, "always end with !") {
		t.Errorf("%+v", r)
	}
}

func TestConjureDoubts(t *testing.T) {
	// Two versions disagree. Whichever is shown, Enter takes the other one's
	// result, and the next version has to give that.
	fixed := "```js\nfunction main(args, stdin) { const t = (args.length ? read(args[0]) : stdin).toUpperCase(); return %s }\n```"
	w := conjureSetup(t, "1\n\ny\n", shoutPlan, shoutCode, shoutCode2, fmt.Sprintf(fixed, "t"), fmt.Sprintf(fixed, "t + '!'"))
	text, err := newShout(t, "loud")
	if err != nil || !strings.Contains(text, "or     | HI") || !strings.Contains(text, "do not agree") || !strings.Contains(text, conjurePrintsNote) {
		t.Fatalf("%v, asked %q\n%s", err, w.asked, text)
	}
	r, _, _ := conjureStore().Load("shout")
	first, _, _ := strings.Cut(strings.SplitAfter(text, "gives  | ")[1], "\n")
	if len(r.Examples) != 2 || r.Examples[0].Gives == first {
		t.Errorf("first shown %q, kept %+v", first, r.Examples)
	}
}

func TestConjureStops(t *testing.T) {
	for name, typed := range map[string]string{"declined": "n\n", "no answer": "", "other answers": "maybe\n9\n0\nn\n"} {
		conjureSetup(t, typed, shoutPlan, shoutCode, shoutCode)
		if _, err := newShout(t, "loud"); err == nil || conjureStore().Has("shout") {
			t.Errorf("%s: %v, saved %v", name, err, conjureStore().Has("shout"))
		}
	}
	conjureSetup(t, "", `{"cannot":"It needs the network."}`)
	if _, err := newShout(t, "the weather"); err == nil || !strings.Contains(err.Error(), "needs the network.\n") || !strings.HasSuffix(err.Error(), `lt agent "the weather"`) {
		t.Errorf("%v", err)
	}
	for _, wish := range []string{`say "hi"`, "$(date)", "`date`", `a\b`, "%PATH%", "hey!"} {
		if got := conjureAgentLine(wish); got != `lt agent "..."` {
			t.Errorf("a shell would read %q in its own way: %s", wish, got)
		}
	}
	conjureSetup(t, "y\n")
	conjureTerminal = func() bool { return false }
	conjureShown = func() bool { return false }
	if _, err := newShout(t, "loud"); err == nil || !strings.Contains(err.Error(), "run it in a terminal") {
		t.Errorf("without a terminal: %v", err)
	}
}

func TestConjurePrefersPrograms(t *testing.T) {
	made := func(name, typed string, model ...string) (string, bool, *conjureWorld, error) {
		w := conjureSetup(t, typed, model...)
		var ok bool
		_, text, err := conjureOutput(t, func() (err error) {
			ok, err = conjureNew(context.Background(), name, "a wish")
			return err
		})
		return text, ok, w, err
	}
	if _, _, _, err := made("jq", ""); err == nil || !strings.Contains(err.Error(), "already a command") {
		t.Errorf("a program of this computer: %v", err)
	}
	if text, ok, w, err := made("gti", "n\n"); ok || err != nil || !strings.Contains(text, "Did you mean git?") || len(w.asked) != 0 {
		t.Errorf("a typing mistake: %v %v\n%s", ok, err, text)
	}
	if text, ok, w, err := made("slugify", "n\n"); ok || err != nil || len(w.asked) != 0 || !strings.Contains(text, "brew install slugify") || !strings.Contains(text, "homebrew/core") {
		t.Errorf("a package of this name: %v %v\n%s", ok, err, text)
	}
	// The model knows programs that do the same; made-up names stay silent.
	plan := strings.Replace(shoutPlan, `"existing":[]`, `"existing":["madeup","--evil","jq"]`, 1)
	if text, ok, w, err := made("shout", "n\n", plan); ok || err != nil || strings.Contains(text, "madeup") || !strings.Contains(text, "You already have jq") || strings.Join(w.list, " ") != "shout madeup" {
		t.Errorf("a program with this purpose: %v %v %v\n%s", ok, err, w.list, text)
	}
}

func TestConjureMissing(t *testing.T) {
	missing := func(name string, args ...string) (string, string, error) {
		return conjureOutput(t, func() error { return conjureMissing(context.Background(), name, args) })
	}
	for _, tc := range []struct {
		name, typed, want string
		terminal          bool
	}{
		{"gti", "", "Did you mean git?", true},
		{"Get-Thing", "", "command not found", true},
		{"shout", "\n", "Make it with lt?", true},
		{"shout", "", "lt conjure shout", false},
	} {
		w := conjureSetup(t, tc.typed)
		conjureTerminal = func() bool { return tc.terminal }
		if _, text, err := missing(tc.name); err != nil || w.exit != 127 || len(w.asked) != 0 || !strings.Contains(text, tc.want) {
			t.Errorf("%s: exit %d, %v, %q", tc.name, w.exit, err, text)
		}
	}

	// Made and used at once; the next time there is no question.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("f", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	conjureSetup(t, "y\nloud\ny\n", shoutPlan, shoutCode, shoutCode)
	if out, text, err := missing("shout", "f"); err != nil || out != "X\n" {
		t.Errorf("%q %v\n%s", out, err, text)
	}
	if out, text, err := missing("shout", "f"); err != nil || out != "X\n" || text != "" {
		t.Errorf("%q %v\n%s", out, err, text)
	}
}

func TestConjureFixAndShare(t *testing.T) {
	conjureSetup(t, "y\ny\n", shoutPlan, shoutCode, shoutCode, shoutPlan, shoutCode2)
	if _, err := newShout(t, "loud"); err != nil {
		t.Fatal(err)
	}
	if _, text, err := conjureOutput(t, func() error { return conjureFix(context.Background(), "shout", "end with !") }); err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	r, _, _ := conjureStore().Load("shout")
	if len(r.Examples) != 2 || r.Examples[1].Gives != "HO!" || r.About != "loud\nend with !" {
		t.Errorf("%+v", r)
	}
	recipe, _, err := conjureOutput(t, func() error { return runConjureShow(nil, []string{"shout"}) })
	if err != nil || strings.Contains(recipe, "function") {
		t.Fatalf("a recipe holds no code: %v\n%s", err, recipe)
	}
	list, _, _ := conjureOutput(t, func() error { return runConjureList(nil, nil) })
	if !strings.Contains(list, "shout  loud\n") {
		t.Errorf("list %q", list)
	}

	// A change that touches nothing old shows only what is new.
	conjureSetup(t, "y\n", strings.Replace(shoutPlan, `"stdin":"ho"`, `"stdin":"new"`, 1), shoutCode2)
	if err := os.MkdirAll(conjureStore().Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := conjureStore().Save(r, "function main(args, stdin) { return (args.length ? read(args[0]) : stdin).toUpperCase() + '!' }"); err != nil {
		t.Fatal(err)
	}
	_, text, err := conjureOutput(t, func() error { return conjureFix(context.Background(), "shout", "take new") })
	if r, _, _ := conjureStore().Load("shout"); err != nil || !strings.Contains(text, "same as before: 2") || !strings.Contains(text, "NEW!") || strings.Contains(text, "HO!") || len(r.Examples) != 3 {
		t.Errorf("%v %+v\n%s", err, r, text)
	}

	// Someone else builds it from the recipe; the examples decide.
	path := filepath.Join(t.TempDir(), "shout.yaml")
	if err := os.WriteFile(path, []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	w := conjureSetup(t, "y\n", shoutCode, shoutCode2)
	if _, text, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), path) }); err != nil || len(w.asked) != 2 || !strings.Contains(text, "all 2 examples pass") {
		t.Errorf("%v after %d\n%s", err, len(w.asked), text)
	}
	if _, _, err := conjureOutput(t, func() error { return runConjureRemove(nil, []string{"shout"}) }); err != nil || conjureStore().Has("shout") {
		t.Errorf("remove: %v", err)
	}
}

func TestConjureHook(t *testing.T) {
	for shell, want := range map[string]string{"bash": "command_not_found_handle()", "zsh": "command_not_found_handler()", "fish": "fish_command_not_found", "powershell": "CommandNotFoundAction"} {
		out, _, err := conjureOutput(t, func() error { return runConjureHook(nil, []string{shell}) })
		if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "conjure missing") || strings.Contains(out, "%!") {
			t.Errorf("%s: %v\n%s", shell, err, out)
		}
	}
	if err := runConjureHook(nil, []string{"cmd"}); err == nil {
		t.Error("a hook for cmd")
	}
}
