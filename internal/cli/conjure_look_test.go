package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

const gamesCode = "```js\nfunction main() { return listFiles(1).map(f => /\"name\"\\s+\"(.*)\"/.exec(read(f.path))[1]).sort().join('\\n') }\n```"

// gamesWorld has a folder with two games, and a model that finds it.
func gamesWorld(t *testing.T, typed string, model ...string) (*conjureWorld, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "games")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"app_1.acf": "\"name\"  \"Zebra Zone\"\n", "app_2.acf": "\"name\"  \"Alpine Adventure\"\n", "private.txt": "hush"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	look := `{"folders":[{"folder":` + quoteJSON(dir) + `,"files":["app_*.acf"],"read":true,"why":"one file per game"}]}`
	plan := `{"usage":"games","details":"","uses":[{"found":[{"name":"app_9.acf","text":"\"name\"  \"Made\"\n"}]}]}`
	w := conjureSetup(t, typed, append([]string{look}, append([]string{plan}, model...)...)...)
	w.kind = "LOOK"
	sees := conjureSees
	conjureSees = func() bool { return true }
	t.Cleanup(func() { conjureSees = sees })
	return w, dir
}

func quoteJSON(s string) string { return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"` }

func TestConjureLooksAroundAfterAYes(t *testing.T) {
	w, dir := gamesWorld(t, "y\ny\n", gamesCode, gamesCode)
	_, text, err := conjureOutput(t, func() error { _, err := conjureNew(t.Context(), "games", "list my games"); return err })
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	for _, want := range []string{"app_*.acf (reads their text)", "one file per game", "2 found", "at 2 of your files", "Alpine Adventure", "your model (test) sees"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if !strings.Contains(w.asked[1], "Zebra Zone") || strings.Contains(strings.Join(w.asked, ""), "hush") {
		t.Error("the model saw too little or too much")
	}
	r, _, err := conjureStore().Load("games")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := r.YAML(); strings.Contains(string(b), "Zebra") || !strings.Contains(string(b), "app_*.acf") {
		t.Errorf("the recipe:\n%s", b)
	}
	run := func() (string, string) {
		out, text, err := conjureOutput(t, func() error { return conjureRun("games", nil, false) })
		if err != nil {
			t.Error(err)
		}
		return out, text
	}
	conjureTerminal = func() bool { return false }
	if out, text := run(); out != "Alpine Adventure\nZebra Zone\n" {
		t.Errorf("%q %s", out, text)
	}
	// Someone changes what it asks for: the approval is gone.
	r.Needs.Folders[0].Files = []string{"*"}
	r.Examples[0].Found[0].Name = "app_9.acf"
	if err := conjureStore().Save(r, "function main() { return listFiles().map(f => read(f.path)).join('') }"); err != nil {
		t.Fatal(err)
	}
	conjureSees = func() bool { return false }
	if out, text := run(); out != "" || w.exit != 1 || !strings.Contains(text, "lt conjure allow games") {
		t.Errorf("ran without an approval: %q %s", out, text)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
}

func TestConjureLooksNowhereAfterANo(t *testing.T) {
	w, _ := gamesWorld(t, "n\n")
	_, text, err := conjureOutput(t, func() error { _, err := conjureNew(t.Context(), "games", "list my games"); return err })
	if err == nil || conjureStore().Has("games") || len(w.asked) != 1 {
		t.Errorf("%v, asked %d times\n%s", err, len(w.asked), text)
	}
}

func TestConjureOtherFolders(t *testing.T) {
	_, dir := gamesWorld(t, "f\nnowhere\nPLACE\n\ny\ny\n", gamesCode, gamesCode)
	other := filepath.Join(filepath.Dir(dir), "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "app_3.acf"), []byte("\"name\"  \"Third\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conjureIn.Reset(strings.NewReader("f\nnowhere\n" + other + "\n\ny\ny\n"))
	_, text, err := conjureOutput(t, func() error { _, err := conjureNew(t.Context(), "games", "list my games"); return err })
	if err != nil || !strings.Contains(text, "Third") || strings.Contains(text, "Zebra") {
		t.Errorf("%v\n%s", err, text)
	}
	r, _, _ := conjureStore().Load("games")
	if b, _ := r.YAML(); strings.Contains(string(b), "other") {
		t.Errorf("the folder that the user typed is in the recipe:\n%s", b)
	}
}

func TestConjureAddAsksWhatItMayLookAt(t *testing.T) {
	_, dir := gamesWorld(t, "")
	r := conjure.Recipe{Name: "games", Usage: "games", About: "my games",
		Needs:    conjure.Needs{Folders: []conjure.Folder{{Folder: filepath.ToSlash(dir), Files: []string{"app_*.acf"}, Read: true}}},
		Examples: []conjure.Example{{Found: []conjure.Found{{Name: "app_9.acf", Text: "\"name\"  \"Made\"\n"}}, Gives: "Made"}}}
	w := conjureSetup(t, "n\n")
	_, text, err := conjureOutput(t, func() error { _, err := conjureAddRecipe(t.Context(), r); return err })
	if err == nil || len(w.asked) != 0 || !strings.Contains(text, "app_*.acf") {
		t.Errorf("%v\n%s", err, text)
	}
	w = conjureSetup(t, "y\ny\n", gamesCode)
	_, text, err = conjureOutput(t, func() error { _, err := conjureAddRecipe(t.Context(), r); return err })
	if err != nil || strings.Contains(w.asked[0], "Zebra") {
		t.Fatalf("%v\n%s", err, text)
	}
	if _, ok := conjureStore().Grant(r); !ok {
		t.Error("the approval was not kept")
	}
	if out, _, err := conjureOutput(t, func() error { return conjureRun("games", nil, false) }); err != nil || !strings.HasPrefix(out, "Alpine") {
		t.Errorf("%q %v", out, err)
	}
}
