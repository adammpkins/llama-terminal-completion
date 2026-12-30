package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

const twoWays = "```js\nfunction main(args, stdin) { const t = (args.length ? read(args[0]) : stdin).toUpperCase(); return %s }\n```"

// firstShown gives what stands after label in each use that was shown.
func firstShown(text, label string) []string {
	var out []string
	for _, part := range strings.Split(text, label)[1:] {
		line, _, _ := strings.Cut(part, "\n")
		out = append(out, strings.TrimSpace(line))
	}
	return out
}

func TestConjureAsksAboutEachDoubt(t *testing.T) {
	for _, tt := range []struct {
		typed string
		label string   // which of the shown results must be saved
		uses  []int    // of the shown uses, the ones that are saved
		more  []string // what the model answers after the two versions
	}{
		{"y\n1\n1\n", "gives  | ", []int{0, 1}, nil},
		{"y\nwhat\n\n1\n1\n", "gives  | ", []int{0, 1}, nil}, // asks again until it gets an answer
		{"Y\n2\n2\n", "or     | ", []int{0, 1}, []string{"t", "t + '!'"}},
		{"y\ns\n1\n", "gives  | ", []int{1}, nil},
		{"y\ns\n2\n", "or     | ", []int{1}, []string{"t", "t + '!'"}},
	} {
		model := []string{shoutPlan, shoutCode, shoutCode2}
		for _, m := range tt.more {
			model = append(model, fmt.Sprintf(twoWays, m))
		}
		conjureSetup(t, tt.typed, model...)
		text, err := newShout(t, "loud")
		if err != nil {
			t.Errorf("%q: %v\n%s", tt.typed, err, text)
			continue
		}
		shown := firstShown(text, tt.label)
		r, _, err := conjureStore().Load("shout")
		if err != nil || len(r.Examples) != len(tt.uses) {
			t.Errorf("%q: saved %+v %v\n%s", tt.typed, r.Examples, err, text)
			continue
		}
		for i, u := range tt.uses {
			if r.Examples[i].Gives != shown[u] {
				t.Errorf("%q: example %d gives %q, chosen was %q", tt.typed, i, r.Examples[i].Gives, shown[u])
			}
		}
	}
	for _, typed := range []string{"y\n", "y\n1\n", "y\nn\n", "y\ns\ns\nn\n"} {
		conjureSetup(t, typed, shoutPlan, shoutCode, shoutCode2)
		if text, err := newShout(t, "loud"); err == nil || conjureStore().Has("shout") {
			t.Errorf("%q: %v, saved %v\n%s", typed, err, conjureStore().Has("shout"), text)
		}
	}
}

func TestConjureRunSaysWhenItGotNothing(t *testing.T) {
	conjureSetup(t, "")
	_, code, _ := strings.Cut(strings.TrimSuffix(shoutCode, "\n```"), "\n")
	if err := conjureStore().Save(shoutRecipe, code); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("a.txt", []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("empty.txt", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		terminal bool
		args     []string
		hint     bool
	}{{true, nil, true}, {false, nil, false}, {true, []string{"a.txt"}, false}, {true, []string{"empty.txt"}, false}} {
		conjureTerminal = func() bool { return tt.terminal }
		_, text, err := conjureOutput(t, func() error { return conjureRun("shout", tt.args, false) })
		if err != nil || strings.Contains(text, "| lt conjure run shout") != tt.hint || !tt.hint && text != "" && text != "(shout printed nothing)\n" {
			t.Errorf("terminal %v, args %v: %q %v", tt.terminal, tt.args, text, err)
		}
	}
}

func TestConjureOffersTheShelf(t *testing.T) {
	var opened []string
	open, shelf := conjureOpenURL, conjureShelfURL
	t.Cleanup(func() { conjureOpenURL, conjureShelfURL = open, shelf })
	var openErr error
	conjureOpenURL = func(u string) error { opened = append(opened, u); return openErr }

	offer := func(typed string, r conjure.Recipe, entries []conjure.Entry) string {
		t.Helper()
		opened = nil
		conjureSetup(t, "")
		conjureIn = bufio.NewReader(strings.NewReader(typed))
		w := conjureRegistrySetup(t, entries, nil)
		conjureShelfURL = w.server.URL
		if err := conjureStore().Save(r, "function main(args, stdin) { return stdin }"); err != nil {
			t.Fatal(err)
		}
		_, text, _ := conjureOutput(t, func() error { conjureOfferShare(context.Background(), r.Name); return nil })
		return text
	}
	const question = "shared shelf? [y/N]"

	// No, Enter and no answer: nothing more is shown and nothing is opened.
	for _, typed := range []string{"n\n", "\n", ""} {
		if text := offer(typed, shoutRecipe, nil); !strings.Contains(text, question) || strings.Contains(text, "examples:") || len(opened) > 0 {
			t.Errorf("%q: opened %v\n%s", typed, opened, text)
		}
	}
	// The recipe is shown before anything leaves the computer.
	text := offer("y\nn\n", shoutRecipe, nil)
	if len(opened) > 0 || !strings.Contains(text, "private") || !strings.Contains(text, "examples:") || !strings.Contains(text, "a b.txt") {
		t.Errorf("opened %v\n%s", opened, text)
	}
	text = offer("y\ny\n", shoutRecipe, nil)
	if len(opened) != 1 {
		t.Fatalf("opened %v\n%s", opened, text)
	}
	u, err := url.Parse(opened[0])
	b, _ := shoutRecipe.YAML()
	if err != nil || u.Host != "github.com" || u.Path != "/adammpkins/lt-commands/new/main" || u.Query().Get("filename") != "commands/shout.yaml" || u.Query().Get("value") != string(b) {
		t.Errorf("%v %v", u, err)
	}
	if strings.Contains(opened[0], "+") {
		t.Errorf("spaces must be %%20: %s", opened[0])
	}
	// Too long for an address: the page opens empty, and lt says to paste.
	long := shoutRecipe
	long.Examples = append([]conjure.Example{{Stdin: strings.Repeat("ä", 3000), Gives: "x"}}, long.Examples...)
	text = offer("y\ny\n", long, nil)
	if len(opened) != 1 || strings.Contains(opened[0], "value=") || !strings.Contains(strings.ToLower(text), "paste") {
		t.Errorf("opened %v", opened)
	}
	// No browser: the short link is printed instead.
	openErr = errors.New("no browser")
	if text = offer("y\ny\n", shoutRecipe, nil); !strings.Contains(text, "https://github.com/adammpkins/lt-commands/new/main?filename=commands/shout.yaml\n") {
		t.Errorf("no link:\n%s", text)
	}
	openErr = nil
	// Not asked: the shelf has that name, another shelf or none is set, or
	// nobody can see the question.
	if text = offer("y\ny\n", shoutRecipe, []conjure.Entry{{Name: "shout", About: "x"}}); text != "" {
		t.Errorf("already there: %s", text)
	}
	for name, change := range map[string]func(){
		"off":         func() { conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{}, false } },
		"other shelf": func() { conjureShelfURL = "https://example.test" },
		"no terminal": func() { conjureTerminal = func() bool { return false } },
		"not shown":   func() { conjureShown = func() bool { return false } },
	} {
		offer("n\n", shoutRecipe, nil)
		conjureIn = bufio.NewReader(strings.NewReader("y\ny\n"))
		change()
		_, text, _ := conjureOutput(t, func() error { conjureOfferShare(context.Background(), "shout"); return nil })
		if text != "" || len(opened) > 0 {
			t.Errorf("%s: %q %v", name, text, opened)
		}
	}
}
