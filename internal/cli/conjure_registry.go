package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/spf13/cobra"
)

// conjureRegistry gives the registry that holds shared recipes, and whether
// to contact it at all. Tests replace it so that nothing leaves the machine.
var conjureRegistry = func() (conjure.Registry, bool) {
	if cfg == nil || strings.EqualFold(strings.TrimSpace(cfg.ConjureRegistry), "off") {
		return conjure.Registry{}, false
	}
	url := strings.TrimSpace(cfg.ConjureRegistry)
	if url == "" {
		url = conjure.DefaultRegistry
	}
	return conjure.Registry{URL: url}, true
}

// registryOffer looks for a shared recipe with exactly this name. The typed
// name is never sent anywhere: only the whole index is fetched, and a registry
// that cannot be reached changes nothing.
func registryOffer(ctx context.Context, name string) (conjure.Entry, bool) {
	reg, ok := conjureRegistry()
	if !ok {
		return conjure.Entry{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	entries, err := reg.Index(ctx)
	if err != nil {
		return conjure.Entry{}, false
	}
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return conjure.Entry{}, false
}

// runConjureSearch lists the shared recipes whose name, usage or about holds
// every word of the query.
func runConjureSearch(_ *cobra.Command, args []string) error {
	reg, ok := conjureRegistry()
	if !ok {
		fmt.Println("The registry is off: set conjure_registry in your config to search shared recipes.")
		return nil
	}
	entries, err := reg.Index(context.Background())
	if err != nil {
		return err
	}
	hits := conjure.Search(entries, strings.Join(args, " "))
	if len(hits) == 0 {
		fmt.Println("Nothing in the registry matches.")
		return nil
	}
	width := 0
	for _, e := range hits {
		width = max(width, len(e.Name))
	}
	for _, e := range hits {
		about := []rune(cleanLine(e.About))
		if len(about) > 70 {
			about = append(about[:69], '…')
		}
		fmt.Printf("%-*s  %s\n", width, e.Name, string(about))
	}
	return nil
}

// runConjureShare prints a recipe so that it can be put in the public
// repository. It sends nothing.
func runConjureShare(_ *cobra.Command, args []string) error {
	r, _, err := conjureStore().Load(args[0])
	if err != nil {
		return err
	}
	b, err := r.YAML()
	if err != nil {
		return err
	}
	conjureSay("Read the examples before you share them: they can hold private data.\n")
	if err := conjurePrint(string(b)); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Paste the recipe into https://github.com/adammpkins/lt-commands/new/main?filename=commands/%s.yaml\n", args[0])
	return nil
}

// isRecipeFile reports whether arg names a recipe file rather than a name in
// the registry: a path, or a name ending in .yaml or .yml. That a file of the
// same name lies in the current folder does not count.
func isRecipeFile(arg string) bool {
	if strings.ContainsAny(arg, `/\`) {
		return true
	}
	lower := strings.ToLower(arg)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

// conjureAddRecipe shows r, asks, and builds it when the user says yes. It
// reports whether it did.
func conjureAddRecipe(ctx context.Context, r conjure.Recipe) (bool, error) {
	store := conjureStore()
	if store.Has(r.Name) {
		return false, fmt.Errorf("you already have a command %s", r.Name)
	}
	if slices.Contains(append(conjurePrograms(), shellBuiltins...), r.Name) {
		return false, fmt.Errorf("%s is already a command on this computer", r.Name)
	}
	if !conjureTerminal() {
		return false, errors.New("lt conjure add asks before it builds: run it in a terminal")
	}
	conjureSay("%s\n  %s\n", cleanLine(conjureUsage(r.Name, r.Usage)), strings.ReplaceAll(strings.TrimSpace(clean(r.About)), "\n", "\n  "))
	if r.Writes {
		conjureSay("\n%s", conjureWritesNote)
	}
	// All of it: the code must do what a line that is left out asks for, too.
	defer func(n int) { conjureTextLines = n }(conjureTextLines)
	conjureTextLines = math.MaxInt
	for i, e := range r.Examples {
		conjureSay("\n%d  %s\n%s", i+1, conjureUse(r.Name, e), conjureGives(conjure.Result{Example: e}, r.Writes))
	}
	writes := ""
	if r.Writes {
		writes = ", which writes files,"
	}
	if ok, err := conjureYes("\nBuild this command" + writes + " with " + cleanLine(cfg.Model) + "?"); err != nil || !ok {
		return false, err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	r.Usage = conjureUsage(r.Name, r.Usage)
	code, _, err := conjure.Builder{Ask: conjureAsk}.Build(ctx, r, nil, "", "")
	if err != nil {
		return false, conjureFailed(err)
	}
	if err := store.Save(r, code); err != nil {
		return false, err
	}
	conjureRelink(r.Name)
	conjureSay("Built, and all %d examples pass. Use it:  lt conjure run %s\n", len(r.Examples), r.Usage)
	return true, nil
}
