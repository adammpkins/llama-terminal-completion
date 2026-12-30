package cli

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

func saveShout(t *testing.T) {
	t.Helper()
	r := conjure.Recipe{Name: "shout", Usage: "shout", About: "loud", Examples: []conjure.Example{{Stdin: "a", Gives: "A"}}}
	if err := conjureStore().Save(r, "function main(args, stdin) { return stdin.toUpperCase() }"); err != nil {
		t.Fatal(err)
	}
}

// No question where it would not be seen, or where the answer to it would be
// taken from the next line that the user types.
func TestConjureMissingDoesNotAsk(t *testing.T) {
	for name, set := range map[string]func(){
		"output captured": func() { conjureShown = func() bool { return false } },
		"the hook says":   func() { t.Setenv("LT_CONJURE_NOASK", "0") },
	} {
		w := conjureSetup(t, "y\n")
		set()
		_, text, err := conjureOutput(t, func() error { return conjureMissing(context.Background(), "shout", nil) })
		if err != nil || w.exit != 127 || strings.Contains(text, "Make it") || !strings.Contains(text, "lt conjure shout") {
			t.Errorf("%s: exit %d %v %q", name, w.exit, err, text)
		}
	}
}

func TestConjureMissingHandsOver(t *testing.T) {
	t.Setenv("LT_CONJURE_EARLIER", "1")
	for name, want := range map[string]int{"Get-Thing": exitHandOver, "shout": exitHandOver, "gti": 127} {
		w := conjureSetup(t, "")
		conjureTerminal = func() bool { return false }
		_, text, err := conjureOutput(t, func() error { return conjureMissing(context.Background(), name, nil) })
		if err != nil || w.exit != want || (want == exitHandOver) != (text == "") {
			t.Errorf("%s: exit %d %v %q", name, w.exit, err, text)
		}
	}
}

func TestConjureHookArgs(t *testing.T) {
	want := []string{`a "b"`, "", "é ☕", `c\`}
	t.Setenv("LT_CONJURE_ARGS", base64.StdEncoding.EncodeToString([]byte(strings.Join(want, "\x00")+"\x00")))
	got, err := conjureHookArgs(nil)
	if err != nil || !slices.Equal(got, want) || os.Getenv("LT_CONJURE_ARGS") != "" {
		t.Errorf("%q %v", got, err)
	}
	if got, _ := conjureHookArgs([]string{"x"}); !slices.Equal(got, []string{"x"}) {
		t.Errorf("%q", got)
	}
}

func TestConjureText8(t *testing.T) {
	old := getOS
	defer func() { getOS = old }()
	for goos, want := range map[string]string{"windows": "a\nb\n", "linux": "a\r\nb\n"} {
		getOS = func() string { return goos }
		if got := conjureText8("\ufeffa\r\nb\n"); got != want {
			t.Errorf("%s: %q", goos, got)
		}
	}
}

func TestConjureLink(t *testing.T) {
	conjureSetup(t, "")
	old, oldOS := conjureExecutable, getOS
	defer func() { conjureExecutable, getOS = old, oldOS }()
	exe := filepath.Join(t.TempDir(), "it's lt")
	if err := os.WriteFile(exe, []byte("program"), 0o700); err != nil {
		t.Fatal(err)
	}
	conjureExecutable = func() (string, error) { return exe, nil }
	saveShout(t)

	for goos, want := range map[string]string{"linux": `it'\''s lt' conjure run shout "$@"`, "windows": "program"} {
		getOS = func() string { return goos }
		for range 2 { // again, as after an update
			if _, _, err := conjureOutput(t, func() error { return conjureLink(nil) }); err != nil {
				t.Fatalf("%s: %v", goos, err)
			}
		}
		b, err := os.ReadFile(launcherPath("shout"))
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s: %q %v", goos, b, err)
		}
	}
	if err := conjureLink([]string{"nothere"}); err == nil {
		t.Error("a launcher for no command")
	}

	// lt under the name of a command, in the folder of the launchers, runs it.
	if _, ok := conjureLaunched(); ok {
		t.Error("lt taken for a launcher")
	}
	conjureExecutable = func() (string, error) { return launcherPath("shout"), nil }
	if args, ok := conjureLaunched(); !ok || !slices.Equal(args[:3], []string{"conjure", "run", "shout"}) {
		t.Errorf("%q %v", args, ok)
	}

	// A command made later gets its launcher by itself.
	if err := os.Remove(launcherPath("shout")); err != nil {
		t.Fatal(err)
	}
	conjureExecutable = func() (string, error) { return exe, nil }
	conjureRelink("shout")
	if _, err := os.Stat(launcherPath("shout")); err != nil {
		t.Error(err)
	}

	if _, _, err := conjureOutput(t, func() error { return runConjureRemove(nil, []string{"shout"}) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(launcherPath("shout")); err == nil {
		t.Error("the launcher stayed")
	}
}

func TestPowershellString(t *testing.T) {
	for in, want := range map[string]string{
		`C:\it's\lt.exe`: `'C:\it''s\lt.exe'`,
		`C:\José’\lt`:    `('C:\Jos'+[char]0x00E9+''+[char]0x2019+'\lt')`,
	} {
		if got := powershellString(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

// A well-known program that is not installed: no question that could only end in
// a refusal, and the refusal does not claim that it is here.
func TestConjureWellKnownName(t *testing.T) {
	w := conjureSetup(t, "y\n")
	_, text, err := conjureOutput(t, func() error { return conjureMissing(context.Background(), "rg", nil) })
	if err != nil || w.exit != 127 || strings.Contains(text, "Make it") {
		t.Errorf("exit %d %v %q", w.exit, err, text)
	}
	if _, err := conjureNew(context.Background(), "rg", "x"); err == nil || !strings.Contains(err.Error(), "well-known") {
		t.Errorf("%v", err)
	}
}
