package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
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

// A wrong place is corrected before the user is asked.
func TestConjureLooksForTheRightPlace(t *testing.T) {
	_, dir := gamesWorld(t, "y\ny\n", gamesCode, gamesCode)
	wrong := `{"folders":[{"folder":` + quoteJSON(filepath.Dir(dir)) + `,"files":["nothing_*.acf"],"read":true,"why":"a guess"}]}`
	ask, told := conjureAsk, ""
	guessed := false
	conjureAsk = func(ctx context.Context, m []client.ChatMessage) (string, error) {
		last := m[len(m)-1].Content
		if !guessed && strings.Contains(last, "say what it has to look at") {
			guessed = true
			return wrong, nil
		}
		if strings.Contains(last, "That did not work") {
			told = last
		}
		return ask(ctx, m)
	}
	_, text, err := conjureOutput(t, func() error { _, err := conjureNew(t.Context(), "games", "list my games"); return err })
	if err != nil || strings.Contains(text, "a guess") || !strings.Contains(text, "2 found") {
		t.Errorf("%v\n%s", err, text)
	}
	if !strings.Contains(told, "no file on this computer fits") || strings.Contains(told, "app_1.acf") {
		t.Errorf("the model was told: %s", told)
	}
}

// The user is not asked for a place that has nothing, when another one has it.
func TestConjureLeavesOutEmptyPlaces(t *testing.T) {
	_, dir := gamesWorld(t, "")
	right := conjure.Folder{Folder: dir, Files: []string{"app_*.acf"}, Read: true}
	n := conjure.Needs{Folders: []conjure.Folder{
		{Folder: filepath.Dir(dir), Files: []string{"none_*.acf"}},
		{Folder: filepath.Join(dir, "gone"), Files: []string{"*"}}, right,
	}}
	if err := conjureThere(t.Context(), &n); err != nil || len(n.Folders) != 1 || n.Folders[0].Folder != dir {
		t.Errorf("%v, %v", n.Folders, err)
	}
	n.Folders = []conjure.Folder{{Folder: filepath.Join(dir, "gone"), Files: []string{"*"}}}
	if err := conjureThere(t.Context(), &n); err == nil {
		t.Error("a folder that is not there was accepted")
	}
}

// The model knows the folder's name, but not where it is on this computer.
func TestConjureFindsTheSameFolderElsewhere(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(v, home)
	}
	for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramData", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(v, filepath.Join(home, v))
	}
	roots := conjureRoots()
	wrong, right := filepath.Join(roots[1], "Steam"), filepath.Join(roots[0], "Steam")
	if runtime.GOOS == "darwin" {
		wrong, right = filepath.Join(home, "Steam"), filepath.Join(roots[0], "Steam")
	}
	for _, d := range []string{wrong, right} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(right, "app_1.acf"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := conjure.Needs{Folders: []conjure.Folder{{Folder: wrong, Files: []string{"app_*.acf"}}}}
	if err := conjureThere(t.Context(), &n); err != nil || len(n.Folders) != 1 || strings.Contains(n.String(), filepath.Base(filepath.Dir(home))) || !strings.HasPrefix(n.Folders[0].Folder, "~/") || !strings.HasSuffix(n.Folders[0].Folder, filepath.ToSlash(strings.TrimPrefix(right, home))) {
		t.Errorf("%v, %v", n.Folders, err)
	}
}

// A model that only guesses may see the names of the files, after a yes.
func TestConjureShowsNamesAfterAYes(t *testing.T) {
	for _, yes := range []bool{true, false} {
		typed := "y\ny\ny\n"
		if !yes {
			typed = "n\nn\n"
		}
		_, dir := gamesWorld(t, typed, gamesCode, gamesCode)
		root := filepath.Dir(dir)
		for _, v := range []string{"HOME", "USERPROFILE", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "LOCALAPPDATA", "APPDATA"} {
			t.Setenv(v, root)
		}
		wrong := `{"folders":[{"folder":` + quoteJSON(dir) + `,"files":["nothing_*.acf"],"read":true,"why":"a guess"}]}`
		ask, seen := conjureAsk, false
		conjureAsk = func(ctx context.Context, m []client.ChatMessage) (string, error) {
			all := ""
			for _, one := range m {
				all += one.Content
			}
			if strings.Contains(all, "say what it has to look at") {
				if !strings.Contains(all, "app_1.acf") {
					return wrong, nil
				}
				seen = true
				if strings.Contains(all, "Zebra") || !strings.Contains(all, "1 more like it") {
					t.Errorf("the model saw: %s", all)
				}
			}
			return ask(ctx, m)
		}
		_, text, err := conjureOutput(t, func() error { _, err := conjureNew(t.Context(), "games", "list my games"); return err })
		if seen != yes || (err == nil) != yes || !strings.Contains(text, "names of files and folders") {
			t.Errorf("yes=%v: seen %v, %v\n%s", yes, seen, err, text)
		}
	}
}

func TestConjureNamesFoldersThatAreThere(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(v, root)
	}
	at := root
	if runtime.GOOS == "darwin" {
		at = filepath.Join(root, "Library", "Application Support")
	}
	for _, d := range []string{"Steam", "Secret"} {
		if err := os.MkdirAll(filepath.Join(at, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got := conjureOtherPlaces(conjure.Needs{Folders: []conjure.Folder{{Folder: "~/Roaming", Files: []string{"Steam/*/x.vdf"}}}})
	if !strings.Contains(got, "/Steam") || strings.Contains(got, "Secret") {
		t.Error(got)
	}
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
