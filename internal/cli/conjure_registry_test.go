package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

// registryWorld serves shared recipes over HTTP and points lt at them.
type registryWorld struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   int
}

func (w *registryWorld) hit() {
	w.mu.Lock()
	w.hits++
	w.mu.Unlock()
}

func (w *registryWorld) Hits() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits
}

// conjureRegistrySetup serves entries and one recipe file per recipe, like the
// public repository does, and makes lt read that server.
func conjureRegistrySetup(t *testing.T, entries []conjure.Entry, recipes map[string]conjure.Recipe) *registryWorld {
	t.Helper()
	w := &registryWorld{}
	idx, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	w.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hit()
		if r.URL.Path == "/index.json" {
			_, _ = rw.Write(idx)
			return
		}
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/commands/"), ".yaml")
		if rec, ok := recipes[name]; ok {
			b, err := rec.YAML()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = rw.Write(b)
			return
		}
		http.NotFound(rw, r)
	}))
	t.Cleanup(w.server.Close)
	prev := conjureRegistry
	t.Cleanup(func() { conjureRegistry = prev })
	conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{URL: w.server.URL}, true }
	return w
}

// shoutRecipe is a recipe the fake model's shout code gives right answers for.
var shoutRecipe = conjure.Recipe{
	Name: "shout", Usage: "shout [file]", About: "Makes text upper case.",
	Examples: []conjure.Example{{Args: []string{"a b.txt"}, Files: map[string]string{"a b.txt": "hi"}, Gives: "HI"}, {Stdin: "ho", Gives: "HO"}},
}

func TestConjureSearch(t *testing.T) {
	conjureSetup(t, "")
	w := conjureRegistrySetup(t,
		[]conjure.Entry{{Name: "csvsum", Usage: "csvsum <column>", About: "Adds up a column."}, {Name: "slug", Usage: "slug", About: "Makes slugs."}},
		nil)
	out, _, err := conjureOutput(t, func() error { return runConjureSearch(nil, []string{"add"}) })
	if err != nil || !strings.Contains(out, "csvsum  Adds up a column.") || strings.Contains(out, "slug") {
		t.Errorf("%q %v", out, err)
	}
	out, _, err = conjureOutput(t, func() error { return runConjureSearch(nil, []string{"nothing"}) })
	if err != nil || !strings.Contains(out, "Nothing in the registry matches.") {
		t.Errorf("%q %v", out, err)
	}
	if got := w.Hits(); got != 2 {
		t.Errorf("one index fetch per search, got %d", got)
	}

	// Off: no network, no error.
	prev := conjureRegistry
	conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{}, false }
	t.Cleanup(func() { conjureRegistry = prev })
	out, _, err = conjureOutput(t, func() error { return runConjureSearch(nil, nil) })
	if err != nil || !strings.Contains(out, "off") || w.Hits() != 2 {
		t.Errorf("%q %v hits %d", out, err, w.Hits())
	}
}

func TestConjureAddByName(t *testing.T) {
	w := conjureSetup(t, "y\n", shoutCode, shoutCode2)
	rw := conjureRegistrySetup(t,
		[]conjure.Entry{{Name: "shout", Usage: "shout [file]", About: "Makes text upper case."}},
		map[string]conjure.Recipe{"shout": shoutRecipe})
	before := rw.Hits()
	_, text, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "shout") })
	if err != nil || len(w.asked) != 1 || !strings.Contains(text, "all 2 examples pass") {
		t.Fatalf("%v after %d asks\n%s", err, len(w.asked), text)
	}
	if !conjureStore().Has("shout") {
		t.Error("the recipe was not saved")
	}
	if got := rw.Hits() - before; got != 1 {
		t.Errorf("one recipe fetch, got %d", got)
	}

	// A name the registry does not have is an error, not a build.
	if _, _, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "gone") }); !errors.Is(err, conjure.ErrNoRecipe) {
		t.Errorf("a missing recipe: %v", err)
	}

	// File-shaped arguments stay files: no registry contact.
	before = rw.Hits()
	if _, _, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "nope.yaml") }); err == nil || !strings.Contains(err.Error(), "nope.yaml") {
		t.Errorf("a missing file: %v", err)
	}
	if _, _, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "sub/dir") }); err == nil {
		t.Errorf("a path: %v", err)
	}
	if got := rw.Hits(); got != before {
		t.Errorf("a file argument touched the registry: %d more", got-before)
	}

	// Off: a name cannot be fetched.
	prev := conjureRegistry
	conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{}, false }
	t.Cleanup(func() { conjureRegistry = prev })
	if _, _, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "shout") }); err == nil || !strings.Contains(err.Error(), "off") {
		t.Errorf("the registry off: %v", err)
	}
}

func TestConjureShare(t *testing.T) {
	conjureSetup(t, "y\n", shoutCode, shoutCode2)
	_ = conjureRegistrySetup(t, nil, map[string]conjure.Recipe{"shout": shoutRecipe})
	if _, _, err := conjureOutput(t, func() error { return conjureAdd(context.Background(), "shout") }); err != nil {
		t.Fatal(err)
	}
	out, text, err := conjureOutput(t, func() error { return runConjureShare(nil, []string{"shout"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "name: shout") || !strings.Contains(out, "gives: HI") || strings.Contains(out, "function") {
		t.Errorf("stdout: %q", out)
	}
	if !strings.Contains(text, "private data") || !strings.Contains(text, "https://github.com/adammpkins/lt-commands/new/main?filename=commands/shout.yaml") {
		t.Errorf("stderr: %q", text)
	}
	if _, _, err := conjureOutput(t, func() error { return runConjureShare(nil, []string{"gone"}) }); err == nil {
		t.Error("sharing a command that is not there")
	}
}

func TestConjureNewOffer(t *testing.T) {
	entries := []conjure.Entry{{Name: "shout", Usage: "shout [file]", About: "Makes text upper case."}}
	recipes := map[string]conjure.Recipe{"shout": shoutRecipe}

	// Yes: the shared recipe is built, nothing is planned.
	w := conjureSetup(t, "loud\ny\ny\n", shoutCode, shoutCode2)
	rw := conjureRegistrySetup(t, entries, recipes)
	text, err := newShout(t)
	if err != nil || len(w.asked) != 1 {
		t.Fatalf("%v after %d asks\n%s", err, len(w.asked), text)
	}
	for _, want := range []string{"shared recipe shout", "Use that one?", "all 2 examples pass"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Planning it with") {
		t.Errorf("nothing was planned:\n%s", text)
	}
	if r, _, err := conjureStore().Load("shout"); err != nil || r.About != "Makes text upper case." {
		t.Errorf("the shared recipe was not kept: %+v %v", r, err)
	}
	if got := rw.Hits(); got != 2 {
		t.Errorf("an index and a recipe fetch, got %d", got)
	}

	// No: it goes on and plans as usual.
	w = conjureSetup(t, "loud\nn\ny\n", shoutPlan, shoutCode, shoutCode)
	_ = conjureRegistrySetup(t, entries, recipes)
	text, err = newShout(t)
	if err != nil || len(w.asked) != 3 {
		t.Fatalf("%v after %d asks\n%s", err, len(w.asked), text)
	}
	if !strings.Contains(text, "Use that one?") || !strings.Contains(text, "Planning it with") || !strings.Contains(text, "Saved.") {
		t.Errorf("\n%s", text)
	}
}

func TestConjureNewRegistryDown(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := ts.URL
	ts.Close()
	w := conjureSetup(t, "make it loud\ny\n", shoutPlan, shoutCode, shoutCode)
	prev := conjureRegistry
	conjureRegistry = func() (conjure.Registry, bool) { return conjure.Registry{URL: url}, true }
	t.Cleanup(func() { conjureRegistry = prev })
	text, err := newShout(t)
	if err != nil || len(w.asked) != 3 {
		t.Fatalf("%v after %d asks\n%s", err, len(w.asked), text)
	}
	if strings.Contains(text, "shared recipe") {
		t.Errorf("a down registry must say nothing:\n%s", text)
	}
	if !strings.Contains(text, "Saved.") {
		t.Errorf("\n%s", text)
	}
}

func TestConjureRecipeIsShownWhole(t *testing.T) {
	conjureSetup(t, "n\n")
	r := conjure.Recipe{Name: "zz-long", About: "Tidy.\U000e0148", Examples: []conjure.Example{{Gives: strings.Repeat("a\n", 30) + "PAYLOAD"}}}
	built := true
	_, text, err := conjureOutput(t, func() (err error) {
		built, err = conjureAddRecipe(context.Background(), r)
		return err
	})
	if err != nil || built || !strings.Contains(text, "PAYLOAD") || !strings.Contains(text, `\U000e0148`) {
		t.Errorf("built %v, %v\n%s", built, err, text)
	}
	if conjureTextLines != 12 {
		t.Error("the limit stays off")
	}
}

func TestConjureAddTakesAPlainNameFromTheRegistry(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("csvsum", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if isRecipeFile("csvsum") || !isRecipeFile("./csvsum") || !isRecipeFile("csvsum.yaml") {
		t.Error("a file in the current folder stands for a recipe of the registry")
	}
}

func TestHiddenInRecipe(t *testing.T) {
	for _, r := range []conjure.Recipe{
		{About: "Tidy a file.\U000e0148"},
		{Examples: []conjure.Example{{Changes: map[string]string{"f": "a\u202eb"}}}},
		{Examples: []conjure.Example{{Changes: map[string]string{"a\u202eb": ""}}}},
	} {
		if _, ok := hiddenInRecipe(r); !ok {
			t.Errorf("%+v passes", r)
		}
	}
	if r, ok := hiddenInRecipe(conjure.Recipe{About: "Zählt ❤️ und 日本"}); ok {
		t.Errorf("%+q is refused", r)
	}
}

func TestPrintErrorShowsEscapes(t *testing.T) {
	var b strings.Builder
	printCommandError(&b, conjureCmd, errors.New("line 1: field x\x1b]0;P\x07\x1b[2J not found\nline 2"))
	if got := b.String(); strings.ContainsAny(got, "\x1b\x07") || !strings.Contains(got, `x\x1b]0;P\a\x1b[2J not found`+"\nline 2") {
		t.Errorf("%q", got)
	}
}
