package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Conjured commands that look around on the computer: what the user sees of
// that and says yes to. What can be allowed at all is decided in
// internal/conjure (access.go), and so is holding a command to it (live.go).

func init() {
	conjureCmd.AddCommand(&cobra.Command{
		Use: "allow <name>", Short: "Choose again what a conjured command may look at", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			r, _, err := conjureStore().Load(args[0])
			if err != nil {
				return err
			}
			if r.Needs.Empty() {
				fmt.Println(r.Name + " only gets its arguments, the text you pipe in and the files you name.")
				return nil
			}
			if !conjureSees() {
				return errors.New("lt conjure allow asks you: run it in a terminal")
			}
			g, err := conjureAllow(r.Name, r.Needs, false)
			if err != nil {
				return err
			}
			return conjureStore().SaveGrant(r.Name, g)
		},
	})
}

var errConjureNotAllowed = errors.New("not allowed, so it did not run")

// conjureKeep are the folders of lt itself, which no command may see. The
// settings are also read from ~/.config/lt.
func conjureKeep() []string {
	keep := []string{filepath.Dir(conjureStore().Dir)}
	if home, err := os.UserHomeDir(); err == nil {
		keep = append(keep, filepath.Join(home, ".config", "lt"))
	}
	if used := viper.ConfigFileUsed(); used != "" {
		if at, err := filepath.Abs(used); err == nil && strings.EqualFold(filepath.Base(filepath.Dir(at)), "lt") {
			keep = append(keep, filepath.Dir(at))
		}
	}
	return keep
}

// conjureThere tells the model about a folder or a program that is not here.
func conjureThere(n conjure.Needs) error {
	for _, f := range n.Folders {
		if _, err := conjure.Place(f.Folder, conjureKeep()...); err != nil {
			return err
		}
	}
	for _, p := range n.Programs {
		if _, err := p.Locate(); err != nil {
			return err
		}
	}
	return nil
}

// conjureLook finds out what a new command has to look at, asks the user, and
// gives b what it finds there now.
func conjureLook(ctx context.Context, b *conjure.Builder, name, wish string) (conjure.Grant, error) {
	conjureSay("It has to look around on this computer. Asking %s where ...\n", cleanLine(cfg.Model))
	needs, cannot, err := b.Look(ctx, name, wish, conjureThere)
	if err != nil {
		return conjure.Grant{}, err
	}
	if cannot != "" {
		return conjure.Grant{}, fmt.Errorf("lt cannot make this: %s.\nThe agent can run programs and look around, and asks first. Try: %s",
			strings.TrimRight(cleanLine(cannot), "."), conjureAgentLine(wish))
	}
	g, err := conjureAllow(name, needs, true)
	if errors.Is(err, errConjureNotAllowed) {
		conjureSay("You can also give it the text yourself, with a pipe or --sample.\n")
		return g, errConjureStopped
	}
	if err != nil {
		return g, err
	}
	live := conjure.NewLive(ctx, g, conjureKeep()...)
	if b.Sample, err = live.Sample(); err != nil {
		return g, err
	}
	b.Needs = needs
	return g, nil
}

// conjureAllow shows what a command would look at and asks. With model it also
// says what the model gets to see.
func conjureAllow(name string, needs conjure.Needs, model bool) (conjure.Grant, error) {
	g := conjure.Grant{Needs: needs}
	if err := needs.Check(); err != nil {
		return g, err
	}
	for _, p := range needs.Programs {
		at, err := p.Locate()
		if err != nil {
			return g, fmt.Errorf("%s needs a program that is not there: %w", name, err)
		}
		g.Programs = append(g.Programs, at)
	}
	for _, f := range needs.Folders {
		dir, err := conjure.Place(f.Folder, conjureKeep()...)
		dirs := []string{dir}
		if err != nil {
			conjureSay("\n%s looks for %s: %s.\n", name, conjurePatterns(f), cleanLine(err.Error()))
			if dirs, err = conjureFolders(f); err != nil {
				return g, err
			}
		}
		g.Folders = append(g.Folders, dirs)
	}
	for {
		conjureSay("\n%s", conjureAllowText(name, g))
		if model {
			conjureSay("While lt makes it, your model (%s) sees a few file names, the first lines of what it finds, and results that have to be corrected.\n", conjureHost())
		}
		prompt := "Allow this? [y/N] "
		if len(needs.Folders) > 0 {
			prompt = "Allow this? [y/N, f = choose other folders] "
		}
		answer, err := conjureLine(prompt)
		if err != nil {
			return g, err
		}
		switch a := strings.ToLower(answer); {
		case a == "f" && len(needs.Folders) > 0:
			for i, f := range needs.Folders {
				dirs, err := conjureFolders(f)
				if err != nil {
					return g, err
				}
				g.Folders[i] = dirs
			}
			continue
		case a != "y" && a != "yes":
			return g, errConjureNotAllowed
		}
		live, none := conjure.NewLive(context.Background(), g, conjureKeep()...), false
		for i, f := range needs.Folders {
			n, err := live.Count(i + 1)
			if err != nil {
				return g, err
			}
			conjureSay("Files %s: %d found.\n", conjurePatterns(f), n)
			none = none || n == 0
		}
		if model && none {
			// Nothing to show the model, and no result that could be checked.
			more, err := conjureYes("It finds nothing there now, so lt cannot see what such files look like. Choose other folders?")
			if err != nil {
				return g, err
			}
			if !more {
				return g, errConjureStopped
			}
			for i, f := range needs.Folders {
				if g.Folders[i], err = conjureFolders(f); err != nil {
					return g, err
				}
			}
			continue
		}
		return g, nil
	}
}

// conjureFolders lets the user name the folders for f.
func conjureFolders(f conjure.Folder) ([]string, error) {
	conjureSay("Type the full path of each folder with %s. Enter when you are done.\n", conjurePatterns(f))
	var dirs []string
	for {
		line, err := conjureLine("Folder: ")
		if err != nil {
			return nil, err
		}
		if line == "" {
			if len(dirs) == 0 {
				return nil, errConjureStopped
			}
			return dirs, nil
		}
		dir, err := conjure.Place(strings.Trim(line, `"'`), conjureKeep()...)
		if err != nil {
			conjureSay("  %s\n", cleanLine(err.Error()))
			continue
		}
		dirs = append(dirs, dir)
	}
}

func conjurePatterns(f conjure.Folder) string { return cleanLine(strings.Join(f.Files, ", ")) }

func conjureAllowText(name string, g conjure.Grant) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%s has to look at this, every time it runs:\n", name)
	line := func(format string, a ...any) { _, _ = fmt.Fprintf(&b, format+"\n", a...) }
	why := func(s string) {
		if s = cleanLine(s); s != "" {
			line("    why:   %s", s)
		}
	}
	for i, f := range g.Needs.Folders {
		what := "names, sizes and dates only"
		if f.Read {
			what = "reads their text"
		}
		line("  files    %s (%s)", conjurePatterns(f), what)
		for _, dir := range g.Folders[i] {
			if dir == "." {
				dir = "the folder in which you run it"
			}
			line("    in:    %s", conjureName(dir))
		}
		why(f.Why)
	}
	for i, p := range g.Needs.Programs {
		words := make([]string, len(p.Run))
		for j, w := range p.Run {
			if words[j] = conjureName(w); w == "" || strings.ContainsAny(w, " \"'") {
				words[j] = fmt.Sprintf("%q", w)
			}
		}
		line("  runs     %s", strings.Join(words, " "))
		line("    from:  %s", conjureName(g.Programs[i]))
		why(p.Why)
	}
	b.WriteString("lt holds it to this: nothing else, no network, and no change to any file.\n")
	for _, p := range g.Needs.Programs {
		if !p.Known() {
			line("lt does not know %s. It runs with your rights, and lt cannot check what it does: say yes only if you know it.", conjureName(p.Run[0]))
		}
	}
	return b.String()
}

// conjureGranted returns what the user allowed for r on this computer, and asks
// when that is missing or no longer fits.
func conjureGranted(r conjure.Recipe) (conjure.Grant, error) {
	store := conjureStore()
	g, ok := store.Grant(r)
	for i, p := range r.Needs.Programs {
		if !ok {
			break
		}
		at, err := p.Locate()
		if err != nil {
			return g, err
		}
		if at != g.Programs[i] {
			conjureSay("%s is another program now than the one you allowed.\n", p.Run[0])
			ok = false
		}
	}
	if ok {
		return g, nil
	}
	if !conjureSees() {
		return g, fmt.Errorf("it has to look around on this computer, and nobody can allow that here. Run it once in a terminal, or: lt conjure allow %s", r.Name)
	}
	g, err := conjureAllow(r.Name, r.Needs, false)
	if err != nil {
		return g, err
	}
	return g, store.SaveGrant(r.Name, g)
}
