package conjure

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sample(name string) Recipe {
	return Recipe{Name: name, Usage: name + " <column>", About: "Adds up a column.\nEmpty cells count as 0.",
		Examples: []Example{{Args: []string{"b"}, Stdin: "a,b\n1,2\n", Gives: "2"}, {Args: []string{"b", "x.csv"}, Files: map[string]string{"x.csv": "b\n3\n"}, Gives: "3"}}}
}

func TestStore(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "commands")}
	if l, err := s.List(); err != nil || len(l) != 0 {
		t.Fatalf("a new store: %v %v", l, err)
	}
	if s.Has("csvsum") {
		t.Error("has a command that was never saved")
	}
	for _, n := range []string{"slug", "csvsum"} {
		if err := s.Save(sample(n), "code of "+n); err != nil {
			t.Fatal(err)
		}
	}
	r, code, err := s.Load("csvsum")
	if err != nil || code != "code of csvsum" || !reflect.DeepEqual(r, sample("csvsum")) {
		t.Errorf("%+v %q %v", r, code, err)
	}
	if err := s.Save(sample("csvsum"), "second"); err != nil {
		t.Fatal(err)
	}
	if _, code, _ = s.Load("csvsum"); code != "second" {
		t.Errorf("not replaced: %q", code)
	}
	l, err := s.List()
	if err != nil || len(l) != 2 || l[0].Name != "csvsum" || l[1].Name != "slug" {
		t.Errorf("list %v %v", l, err)
	}
	// one broken recipe must not hide the others
	bad := filepath.Join(s.Dir, "broken")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "recipe.yaml"), []byte("name: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := s.List(); err != nil || len(l) != 2 {
		t.Errorf("with a broken one: %v %v", l, err)
	}
	if err := s.Remove("slug"); err != nil || s.Has("slug") {
		t.Errorf("remove: %v", err)
	}
	if err := s.Remove("slug"); err == nil || !strings.Contains(err.Error(), "slug") {
		t.Errorf("remove twice: %v", err)
	}
	if _, _, err := s.Load("slug"); err == nil {
		t.Error("loaded a removed command")
	}
	for _, n := range []string{"", "..", "a/b", `a\b`, "A", "-x", "a b", "x.exe", "con", "nul", strings.Repeat("a", 41)} {
		if ValidName(n) == nil {
			t.Errorf("%q is a valid name", n)
		}
		if s.Save(sample(n), "x") == nil {
			t.Errorf("saved %q", n)
		}
		if s.Has(n) {
			t.Errorf("has %q", n)
		}
		if _, _, err := s.Load(n); err == nil {
			t.Errorf("loaded %q", n)
		}
		if s.Remove(n) == nil {
			t.Errorf("removed %q", n)
		}
	}
	for _, n := range []string{"a1", "csv-sum", "2x", "rename_case"} {
		if err := ValidName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
}

func TestParseRecipe(t *testing.T) {
	b, err := sample("csvsum").YAML()
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRecipe(b)
	if err != nil || !reflect.DeepEqual(r, sample("csvsum")) {
		t.Errorf("%+v %v", r, err)
	}
	for name, text := range map[string]string{
		"no examples":   "name: abc\nusage: abc\nabout: does\n",
		"no about":      "name: abc\nusage: abc\nexamples: [{gives: x}]\n",
		"bad name":      "name: ../abc\nabout: does\nexamples: [{gives: x}]\n",
		"unknown field": "name: abc\nabout: does\ncode: evil\nexamples: [{gives: x}]\n",
		"two recipes":   "name: abc\nabout: does\nexamples: [{gives: x}]\n---\nname: b\n",
		"too big":       "name: abc\nabout: " + strings.Repeat("x", 300<<10) + "\nexamples: [{gives: x}]\n",
		"empty":         "",
	} {
		if _, err := ParseRecipe([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRecipeKeepsText(t *testing.T) {
	for _, s := range []string{"\nActive\n\n  Proto  x\n  TCP\n", "  a\nb", "a\n  b\n", "a\n\n", "\n", "\t\n a", "a: b\n- c\n", "x\n ", "a\u0085b\nc", "\ta\n", "é\n\x1b[0m\n", "a\r\nb\r\n", "#\n%\n", "\x000", "a\x00b\x00", "\x00\n1", "1", "yes", "", " ", "\n\n"} {
		r := Recipe{Name: "x", Usage: "x", About: "y", Examples: []Example{{Stdin: s, Files: map[string]string{"f": s}, Args: []string{"-x", s}, Gives: s}}}
		b, err := r.YAML()
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseRecipe(b)
		if err != nil {
			t.Errorf("%q: %v\n%s", s, err, b)
			continue
		}
		if e := back.Examples[0]; e.Stdin != s || e.Files["f"] != s || e.Args[1] != s || e.Gives != s {
			t.Errorf("%q came back as %+v", s, e)
		}
	}
}
