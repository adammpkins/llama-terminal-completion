package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

const (
	sortPlan  = "```json\n{\"usage\":\"ordered <file>\",\"writes\":true,\"uses\":[{\"args\":[\"f.txt\"],\"files\":{\"f.txt\":\"b\\na\\n\"}}]}\n```"
	sortCode  = "```js\nfunction main(args) { write(args[0], lines(read(args[0])).sort().join('\\n')); return '' }\n```"
	sortCodeR = "```js\nfunction main(args) { write(args[0], lines(read(args[0])).sort().reverse().join('\\n') + '\\n!'); return '' }\n```"
)

// conjureWriting saves a command that writes and puts files into a new folder.
func conjureWriting(t *testing.T, typed, body string, files map[string]string) *conjureWorld {
	t.Helper()
	w := conjureSetup(t, typed)
	sees := conjureSees
	t.Cleanup(func() { conjureSees = sees })
	conjureSees = func() bool { return conjureTerminal() }
	r := conjure.Recipe{Name: "wr", Usage: "wr <file>", About: "x", Writes: true, Examples: []conjure.Example{{Args: []string{"f"}, Files: map[string]string{"f": "x"}, Changes: map[string]string{"f": "y"}}}}
	if err := os.MkdirAll(conjureStore().Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := conjureStore().Save(r, "function main(args, stdin) { "+body+" }"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for n, text := range files {
		if err := os.WriteFile(n, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func conjureFileIs(t *testing.T, name, want string) {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil || string(b) != want {
		t.Errorf("%s is %q (%v), want %q", name, b, err, want)
	}
}

func TestConjureWriteAsks(t *testing.T) {
	const body = `write(args[0], read(args[0]) + "evil\x1b[2K\u202e\n"); write("new.txt", "n"); return "said"`
	run := func(yes bool) (string, string, error) {
		return conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, yes) })
	}
	for name, typed := range map[string]string{"no": "n\n", "enter": "\n", "end of input": "", "another word": "ok\n", "all is not yes": "a\n"} {
		w := conjureWriting(t, typed, body, map[string]string{"f": "1\n"})
		out, text, err := run(false)
		if err != nil || w.exit != 1 || out != "" || !strings.Contains(text, "nothing was changed") {
			t.Errorf("%s: %q %v exit %d\n%s", name, out, err, w.exit, text)
		}
		conjureFileIs(t, "f", "1\n")
		if _, err := os.Stat("new.txt"); err == nil {
			t.Errorf("%s: made a file", name)
		}
	}

	w := conjureWriting(t, "y\n", body, map[string]string{"f": "1\n"})
	out, text, err := run(false)
	if err != nil || w.exit != -1 || out != "said\n" {
		t.Errorf("%q %v exit %d", out, err, w.exit)
	}
	for _, want := range []string{"Change f\n", `+ evil\x1b[2K\u202e`, "New file new.txt\n", "+ n\n", "changes  f  +1 -0", "new      new.txt  +1", "Write this? [y/N]", "Changed 1 file and made 1 file.", "lt conjure undo"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	if strings.ContainsAny(text, "\x1b\u202e") {
		t.Errorf("control characters reach the terminal: %q", text)
	}
	conjureFileIs(t, "f", "1\nevil\x1b[2K\u202e\n")
	conjureFileIs(t, "new.txt", "n\n")

	out, _, err = conjureOutput(t, func() error { return conjureUndo(1, true) })
	if err != nil || !strings.Contains(out, "1  ") || !strings.Contains(out, "wr f  (Changed 1 file and made 1 file)") {
		t.Errorf("%q %v", out, err)
	}
	out, _, err = conjureOutput(t, func() error { return conjureUndo(1, false) })
	if err != nil || !strings.Contains(out, "Took back: wr f") {
		t.Errorf("%q %v", out, err)
	}
	conjureFileIs(t, "f", "1\n")
	if _, err := os.Stat("new.txt"); err == nil {
		t.Error("undo leaves the new file")
	}
	if out, _, err = conjureOutput(t, func() error { return conjureUndo(1, false) }); err != nil || !strings.Contains(out, "nothing to take back") {
		t.Errorf("%q %v", out, err)
	}
}

func TestConjureWriteWithoutTerminal(t *testing.T) {
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	os.Stdin = null
	w := conjureWriting(t, "y\n", `write(args[0], "x")`, map[string]string{"f": "1\n"})
	conjureTerminal = func() bool { return false }
	_, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) })
	if err != nil || w.exit != 1 || !strings.Contains(text, "lt conjure run --yes wr") {
		t.Errorf("%v exit %d\n%s", err, w.exit, text)
	}
	conjureFileIs(t, "f", "1\n")

	// Only before the name is --yes an approval; after it, it is an argument.
	runCmd, _, err := conjureCmd.Find([]string{"run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = conjureOutput(t, func() error { return runCmd.RunE(runCmd, []string{"wr", "f", "--yes"}) }); err != nil {
		t.Error(err)
	}
	conjureFileIs(t, "f", "1\n")
	w.exit = -1
	if _, text, err = conjureOutput(t, func() error { return runCmd.RunE(runCmd, []string{"--yes", "wr", "f"}) }); err != nil || w.exit != -1 || !strings.Contains(text, "changes  f") {
		t.Errorf("%v exit %d\n%s", err, w.exit, text)
	}
	conjureFileIs(t, "f", "x\n")

	// The user cannot see what stands in a file: no question then.
	conjureTerminal = func() bool { return true }
	conjureSees = func() bool { return false }
	if _, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) }); err != nil || strings.Contains(text, "Write this?") {
		t.Errorf("%v\n%s", err, text)
	}
}

func TestConjureWriteChangedWhileAsking(t *testing.T) {
	w := conjureWriting(t, "", `write(args[0], "x")`, map[string]string{"f": "1\n"})
	// The answer comes only after somebody else has changed the file.
	conjureIn.Reset(readerFunc(func(p []byte) (int, error) {
		if err := os.WriteFile("f", []byte("mine\n"), 0o600); err != nil {
			t.Error(err)
		}
		return copy(p, "y\n"), nil
	}))
	_, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) })
	if err != nil || w.exit != 1 || !strings.Contains(text, "changed in the meantime") || !strings.Contains(text, "Nothing was changed.") {
		t.Errorf("%v exit %d\n%s", err, w.exit, text)
	}
	conjureFileIs(t, "f", "mine\n")
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestConjureWriteLongList(t *testing.T) {
	const body = `for (let i = 0; i < 60; i++) write("n" + i, "a\nb\nc\n")`
	conjureWriting(t, "a\nn\n", body, map[string]string{"f": ""})
	_, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) })
	if err != nil || !strings.Contains(text, "more lines") || !strings.Contains(text, "... and 20 more files") || !strings.Contains(text, "a = show all") || strings.Count(text, "New file n59\n") != 1 {
		t.Errorf("%v\n%s", err, text)
	}
	conjureWriting(t, "n\n", `write(args[0], "  a\n")`, map[string]string{"f": "\ta  \n"})
	if _, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) }); err != nil || !strings.Contains(text, "- →   a··") || !strings.Contains(text, "+ ··a") {
		t.Errorf("blanks are not visible: %v\n%s", err, text)
	}
	conjureWriting(t, "n\n", `write(args[0], "b\nc\na\n")`, map[string]string{"f": "a\nb\nc\n"})
	if _, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) }); err != nil || strings.Contains(text, "only the line endings") {
		t.Errorf("a line that moved: %v\n%s", err, text)
	}
	conjureWriting(t, "n\n", `write(args[0], "")`, map[string]string{"f": "a\n"})
	if _, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) }); err != nil || !strings.Contains(text, "EMPTIES") {
		t.Errorf("%v\n%s", err, text)
	}
	w := conjureWriting(t, "", `write(args[0], read(args[0])); return "same"`, map[string]string{"f": "a\n"})
	if out, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"f"}, false) }); err != nil || out != "same\n" || w.exit != -1 || !strings.Contains(text, "no file needs a change") {
		t.Errorf("%q %v\n%s", out, err, text)
	}
}

func newOrdered(t *testing.T) (bool, string, error) {
	t.Helper()
	var saved bool
	_, text, err := conjureOutput(t, func() (err error) {
		saved, err = conjureNew(context.Background(), "ordered", "sort the lines in place")
		return err
	})
	return saved, text, err
}

func TestConjureWriteNew(t *testing.T) {
	// The user is told before anything is built.
	w := conjureSetup(t, "n\n", sortPlan)
	if saved, text, err := newOrdered(t); saved || err != nil || len(w.asked) != 1 || !strings.Contains(text, "WRITES FILES") {
		t.Errorf("%v %v\n%s", saved, err, text)
	}

	t.Chdir(t.TempDir())
	conjureSetup(t, "y\ny\n", sortPlan, sortCode, sortCode)
	saved, text, err := newOrdered(t)
	if !saved || err != nil || !strings.Contains(text, "gives these files:\n   f.txt  | a\n") {
		t.Fatalf("%v %v\n%s", saved, err, text)
	}
	if _, err := os.Stat("f.txt"); err == nil {
		t.Error("a sample was written to the disk")
	}
	r, _, err := conjureStore().Load("ordered")
	if err != nil || !r.Writes || r.Examples[0].Changes["f.txt"] != "a\nb\n" {
		t.Errorf("%+v %v", r, err)
	}
	if list, _, _ := conjureOutput(t, func() error { return runConjureList(nil, nil) }); !strings.Contains(list, "[writes files]") {
		t.Errorf("%q", list)
	}

	// Someone else's recipe says plainly that it writes.
	recipe, _, err := conjureOutput(t, func() error { return runConjureShow(nil, []string{"ordered"}) })
	if err != nil || !strings.Contains(recipe, "writes: true") || !strings.Contains(recipe, "changes:") {
		t.Errorf("%v\n%s", err, recipe)
	}
	path := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(path, []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	conjureSetup(t, "y\n", sortCodeR, sortCode)
	if _, text, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), path) }); err != nil || !strings.Contains(text, "WRITES FILES") || !strings.Contains(text, "which writes files,") || !strings.Contains(text, "all 1 examples pass") {
		t.Errorf("%v\n%s", err, text)
	}
}

func TestConjureWriteCorrections(t *testing.T) {
	// Two versions disagree: Enter takes the files of the other one.
	fixed := "```js\nfunction main(args) { const l = lines(read(args[0])).sort(); write(args[0], %s); return '' }\n```"
	conjureSetup(t, "y\n1\n\ny\n", sortPlan, sortCode, sortCodeR, fmt.Sprintf(fixed, "l.join('\\n')"), fmt.Sprintf(fixed, "l.reverse().join('\\n') + '\\n!'"))
	saved, text, err := newOrdered(t)
	if !saved || err != nil || !strings.Contains(text, "do not agree") || !strings.Contains(text, "Which file is wrong?") {
		t.Fatalf("%v %v\n%s", saved, err, text)
	}

	// A file is typed by hand; first an Enter that corrects nothing.
	conjureSetup(t, "y\n1\n\n1\nf.txt\nb\\na\\n!\n\ny\n", sortPlan, sortCode, sortCode, sortCodeR)
	saved, text, err = newOrdered(t)
	r, _, _ := conjureStore().Load("ordered")
	if !saved || err != nil || len(r.Examples) != 1 || r.Examples[0].Changes["f.txt"] != "b\na\n!\n" {
		t.Errorf("%v %v %+v\n%s", saved, err, r, text)
	}

	// A result that changes nothing is no proof of a command that writes.
	conjureSetup(t, "y\ny\n", sortPlan, "```js\nfunction main() { return '' }\n```", "```js\nfunction main() { return '' }\n```")
	if saved, text, err := newOrdered(t); saved || err == nil {
		t.Errorf("%v %v\n%s", saved, err, text)
	}
}

func TestConjureFixToWrite(t *testing.T) {
	made := func(typed string, model ...string) {
		conjureSetup(t, typed, model...)
		r := conjure.Recipe{Name: "ordered", Usage: "ordered <file>", About: "Sorts.", Examples: []conjure.Example{{Args: []string{"f.txt"}, Files: map[string]string{"f.txt": "b\na\n"}, Gives: "a\nb"}}}
		if err := os.MkdirAll(conjureStore().Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := conjureStore().Save(r, "function main(a) { return lines(read(a[0])).sort().join('\\n') }"); err != nil {
			t.Fatal(err)
		}
	}
	fix := func() (string, error) {
		_, text, err := conjureOutput(t, func() error { return conjureFix(context.Background(), "ordered", "do it in place") })
		return text, err
	}
	made("n\n", sortPlan)
	if text, err := fix(); err != nil || !strings.Contains(text, "Until now it only read files") {
		t.Errorf("%v\n%s", err, text)
	}
	if r, _, _ := conjureStore().Load("ordered"); r.Writes {
		t.Error("it writes without a yes")
	}
	made("y\ny\n", sortPlan, sortCode)
	text, err := fix()
	if r, _, _ := conjureStore().Load("ordered"); err != nil || !r.Writes || r.Examples[0].Changes["f.txt"] != "a\nb\n" || r.Examples[0].Gives != "" {
		t.Errorf("%v %+v\n%s", err, r, text)
	}
}

func TestConjureWhereNamesOnlyLinksInThePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(root, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	here := filepath.Join(root, "here")
	if err := os.Symlink(real, here); err != nil {
		t.Skip("no links here: ", err)
	}
	if err := os.Symlink(filepath.Join(root, "other"), filepath.Join(real, "sub")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(here)
	if got := conjureWhere(conjure.Change{Name: "f", Path: filepath.Join(real, "f")}); got != "f" {
		t.Errorf("a linked current folder: %q", got)
	}
	other := filepath.Join(root, "other", "f")
	if got := conjureWhere(conjure.Change{Name: "sub/f", Path: other}); got != filepath.Join("sub", "f")+" (really "+other+")" {
		t.Errorf("a link in the path: %q", got)
	}
}

// --yes was given for the files that were named, not for where a link in
// somebody else's project leads.
func TestConjureYesDoesNotFollowLinks(t *testing.T) {
	w := conjureWriting(t, "y\n", `write(args[0], "x")`, nil)
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "f"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, "sub"); err != nil {
		t.Skip("no links here: ", err)
	}
	_, text, err := conjureOutput(t, func() error { return conjureRun("wr", []string{"sub/f"}, true) })
	if err != nil || w.exit != 1 || !strings.Contains(text, "a link leads there") {
		t.Errorf("%v exit %d\n%s", err, w.exit, text)
	}
	conjureFileIs(t, filepath.Join(other, "f"), "1\n")
	w.exit = -1
	_, text, err = conjureOutput(t, func() error { return conjureRun("wr", []string{"sub/f"}, false) })
	if err != nil || w.exit != -1 || !strings.Contains(text, "Change "+filepath.Join("sub", "f")+" (really ") {
		t.Errorf("%v exit %d\n%s", err, w.exit, text)
	}
	conjureFileIs(t, filepath.Join(other, "f"), "x\n")
}

func TestConjureWhereCleansTheName(t *testing.T) {
	if got := conjureWhere(conjure.Change{Name: "data.csv/copy.txt/.."}); got != "data.csv" {
		t.Error(got)
	}
}
