package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/spf13/cobra"
)

// maxIndexRecipeBytes is how large one shared recipe may be; a bigger file is
// a paste accident, not a recipe.
const maxIndexRecipeBytes = 256 << 10

// hiddenRune finds the first rune in s that a terminal would act on instead
// of show: a control character other than the line breaks people expect, a
// format character such as a bidi mark, one that shows nothing, or an invalid byte.
func hiddenRune(s string) (rune, bool) {
	if !utf8.ValidString(s) {
		return utf8.RuneError, true
	}
	var before rune
	for _, r := range s {
		unseen := shellrun.Unseen(before, r)
		before = r
		if r != '\n' && r != '\r' && r != '\t' && unicode.IsControl(r) {
			return r, true
		}
		if unseen || unicode.Is(unicode.Cf, r) {
			return r, true
		}
	}
	return 0, false
}

// hiddenInRecipe runs hiddenRune over every text of a parsed recipe, because
// a YAML escape can hide a character from the check of the raw file.
func hiddenInRecipe(r conjure.Recipe) (rune, bool) {
	texts := []string{r.Name, r.Usage, r.About}
	for _, e := range r.Examples {
		texts = append(texts, e.Stdin, e.Gives)
		texts = append(texts, e.Args...)
		for name, text := range e.Files {
			texts = append(texts, name, text)
		}
		for name, text := range e.Changes {
			texts = append(texts, name, text)
		}
	}
	for _, t := range texts {
		if r, ok := hiddenRune(t); ok {
			return r, true
		}
	}
	return 0, false
}

// conjureIndex checks the recipes in dir/commands and, when they are all
// fine, writes dir/index.json.
func conjureIndex(dir string) error {
	_, err := indexRecipes(dir)
	return err
}

// indexRecipes checks every file in dir/commands and, when they are all
// fine, writes dir/index.json and returns the list it holds. It names every
// problem file rather than stopping at the first, and writes nothing when
// there is a problem.
func indexRecipes(dir string) ([]conjure.Entry, error) {
	files, err := os.ReadDir(filepath.Join(dir, "commands"))
	if err != nil {
		return nil, fmt.Errorf("read commands: %s", cleanLine(err.Error()))
	}
	var problems []error
	var recipes []conjure.Recipe
	for _, f := range files {
		name := f.Name()
		problem := func(text string) {
			problems = append(problems, fmt.Errorf("commands/%s: %s", cleanLine(name), cleanLine(text)))
		}
		base, ok := strings.CutSuffix(name, ".yaml")
		if !ok {
			problem("a recipe file ends in .yaml")
			continue
		}
		if !f.Type().IsRegular() {
			problem("it is not a regular file")
			continue
		}
		info, err := f.Info()
		if err != nil {
			problem(err.Error())
			continue
		}
		if info.Size() > maxIndexRecipeBytes {
			problem(fmt.Sprintf("it is %d bytes; the limit is 256 KiB", info.Size()))
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "commands", name))
		if err != nil {
			problem(err.Error())
			continue
		}
		if r, ok := hiddenRune(string(b)); ok {
			problem(fmt.Sprintf("it holds a hidden character, U+%04X", r))
			continue
		}
		r, err := conjure.ParseRecipe(b)
		if err != nil {
			problem(err.Error())
			continue
		}
		if r, ok := hiddenInRecipe(r); ok {
			problem(fmt.Sprintf("it holds a hidden character, U+%04X", r))
			continue
		}
		if r.Name != base {
			problem(fmt.Sprintf("its recipe is named %q", r.Name))
			continue
		}
		if len(r.Examples) < 2 {
			problem(fmt.Sprintf("it has %d examples; a shared recipe needs at least 2", len(r.Examples)))
			continue
		}
		if slices.Contains(shellBuiltins, r.Name) {
			problem(fmt.Sprintf("%q is a name that shells use themselves", r.Name))
			continue
		}
		recipes = append(recipes, r)
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	if len(recipes) == 0 {
		return nil, errors.New("commands has no recipes")
	}
	entries := conjure.Index(recipes)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entries); err != nil {
		return nil, fmt.Errorf("encode index.json: %s", cleanLine(err.Error()))
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), buf.Bytes(), 0o644); err != nil {
		return nil, fmt.Errorf("write index.json: %s", cleanLine(err.Error()))
	}
	return entries, nil
}

var conjureIndexCmd = &cobra.Command{
	Use:    "index [folder]",
	Short:  "Check a folder of shared recipes and write its index.json",
	Hidden: true,
	Args:   cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := "."
		if len(args) == 1 {
			dir = args[0]
		}
		entries, err := indexRecipes(dir)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%d recipes are fine; index.json is up to date\n", len(entries)); err != nil {
			return err
		}
		return nil
	},
}

func init() {
	conjureCmd.AddCommand(conjureIndexCmd)
}
