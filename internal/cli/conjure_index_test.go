package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

const goodRecipe = `name: upper
usage: upper
about: |-
  Makes text upper case.
  More words.
examples:
  - stdin: "abc\n"
    gives: "ABC\n"
  - stdin: "x y\n"
    gives: "X Y\n"
`

func indexFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, "commands", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestConjureIndexWritesTheList(t *testing.T) {
	dir := indexFolder(t, map[string]string{
		"upper.yaml": goodRecipe,
		"lower.yaml": strings.ReplaceAll(goodRecipe, "upper", "lower"),
	})
	if err := conjureIndex(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got []conjure.Entry
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "lower" || got[1].About != "Makes text upper case." {
		t.Errorf("got %+v", got)
	}
	if !strings.HasSuffix(string(b), "]\n") || strings.Contains(string(b), "\r") {
		t.Errorf("the file must end in one line feed and hold no carriage return: %q", b)
	}
}

func TestConjureIndexRefusesABadRecipeAndNamesEveryProblem(t *testing.T) {
	bad := map[string]string{
		"other.yaml":   goodRecipe,                                             // named differently
		"Broken.yaml":  "name: [",                                              // no recipe
		"hidden.yaml":  strings.ReplaceAll(goodRecipe, "Makes", "Makes\u202e"), // reversed text
		"escape.yaml":  strings.ReplaceAll(goodRecipe, "about: |-\n  Makes", "about: \"\\x1b[8m\"\nx: |-\n  Makes"),
		"notes.txt":    "not a recipe",
		"unknown.yaml": strings.ReplaceAll(goodRecipe, "upper", "unknown") + "code: evil\n",
		"cd.yaml":      strings.ReplaceAll(goodRecipe, "upper", "cd"),                                                                                // a shell builtin
		"oneshot.yaml": strings.Replace(strings.ReplaceAll(goodRecipe, "upper", "oneshot"), "  - stdin: \"x y\\n\"\n    gives: \"X Y\\n\"\n", "", 1), // one example
	}
	dir := indexFolder(t, bad)
	err := conjureIndex(dir)
	if err == nil {
		t.Fatal("no error")
	}
	for name := range bad {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is not named in: %v", name, err)
		}
	}
	if strings.ContainsAny(err.Error(), "\x1b\u202e") {
		t.Errorf("the error itself carries control characters: %q", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "index.json")); err == nil {
		t.Error("index.json was written although recipes are bad")
	}
}

func TestConjureIndexIsACommand(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"conjure", "index", "x"})
	if err != nil || cmd.Name() != "index" || !cmd.Hidden {
		t.Errorf("got %v %v", cmd, err)
	}
}
