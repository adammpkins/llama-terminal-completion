package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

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

// conjureRoots are the folders in which programs keep their files.
func conjureRoots() []string {
	home, _ := os.UserHomeDir()
	roots := []string{filepath.Join(home, ".local", "share"), filepath.Join(home, ".config"), home, "/opt", "/usr/share", "/var/lib"}
	switch runtime.GOOS {
	case "windows":
		roots = []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("ProgramData"), os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")}
	case "darwin":
		roots = []string{filepath.Join(home, "Library", "Application Support"), "/Applications", "/Library/Application Support", home}
	}
	return slices.DeleteFunc(roots, func(r string) bool { return !filepath.IsAbs(r) })
}

// conjureSameElsewhere lists the folder under every other root: a model often
// knows the name of a program's folder, but not where it is on this computer.
func conjureSameElsewhere(folder string) []string {
	if rest, ok := strings.CutPrefix(folder, "~"); ok {
		home, _ := os.UserHomeDir()
		folder = home + rest
	}
	in, rel := "", ""
	roots := conjureRoots()
	for _, root := range roots {
		r, err := filepath.Rel(root, filepath.FromSlash(folder))
		if err == nil && r != "." && filepath.IsLocal(r) && len(root) > len(in) {
			in, rel = root, r
		}
	}
	var others []string
	for _, root := range roots {
		if in != "" && root != in {
			others = append(others, filepath.Join(root, rel))
		}
	}
	return others
}

// conjureNamesakes lists the folders among those of programs that have a name
// which the model used itself.
func conjureNamesakes(n conjure.Needs) []string {
	roots := conjureRoots()
	var names, there []string
	for _, f := range n.Folders {
		for _, p := range append([]string{f.Folder}, f.Files...) {
			for _, part := range strings.Split(filepath.ToSlash(p), "/") {
				if len(part) > 2 && !strings.ContainsAny(part, `*?[]{}:~%$\`) && !slices.Contains(names, part) {
					names = append(names, part)
				}
			}
		}
	}
	for _, root := range roots {
		for _, name := range names {
			at := filepath.Join(root, name)
			if info, err := os.Stat(at); err == nil && info.IsDir() && !slices.Contains(roots, at) && !slices.Contains(there, at) {
				if _, err := conjure.Place(at, conjureKeep()...); err == nil {
					there = append(there, at)
				}
			}
		}
	}
	return there[:min(len(there), 8)]
}

// conjureOtherPlaces says where programs keep their files.
func conjureOtherPlaces(n conjure.Needs) string {
	if there := conjureNamesakes(n); len(there) > 0 {
		return "These folders are there: " + filepath.ToSlash(strings.Join(there, ", "))
	}
	return "Programs keep their files in their own folder or in the user's home"
}

// conjureThere tells the model about a folder or a program that is not here, or
// when no file fits. Names of files are not told: nobody said yes to that yet. A
// folder with nothing in it is left out when another one has files. When none
// has any, the same folder in another usual place takes over: the user is asked
// about that one, and the model does not hear of it.
func conjureThere(ctx context.Context, n *conjure.Needs) error {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	hint := conjureOtherPlaces(*n) + ". Name the files that hold the wanted information itself, not an index that leads to them"
	var with []conjure.Folder
	var missing error
	has := func(f conjure.Folder) (bool, error) {
		dir, err := conjure.Place(f.Folder, conjureKeep()...)
		if err != nil {
			return false, fmt.Errorf("%w. %s", err, hint)
		}
		g := conjure.Grant{Needs: conjure.Needs{Folders: []conjure.Folder{f}}, Folders: [][]string{{dir}}}
		count, err := conjure.NewLive(ctx, g, conjureKeep()...).Count(1)
		return count > 0 || ctx.Err() != nil, err
	}
	for _, f := range n.Folders {
		ok, err := has(f)
		if ok {
			with = append(with, f)
		} else if err != nil {
			missing = err
		}
	}
	if len(with) == 0 {
		for _, f := range n.Folders {
			for _, at := range conjureSameElsewhere(f.Folder) {
				// A recipe is shared: it must not hold the user's name.
				f.Folder = filepath.ToSlash(conjure.WithoutHome(at))
				if ok, _ := has(f); ok {
					with = append(with, f)
					break
				}
			}
		}
	}
	switch {
	case len(with) > 0:
		n.Folders = with
	case missing != nil:
		return missing
	case len(n.Folders) > 0:
		return fmt.Errorf("no file on this computer fits these patterns in these folders, so the information is somewhere else. %s", hint)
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
	there := func(n *conjure.Needs) error { return conjureThere(ctx, n) }
	needs, cannot, err := b.Look(ctx, name, wish, there)
	if err == nil && len(needs.Folders) > 0 && there(&needs) != nil {
		// It guessed and guessed. Knowing the names of the files ends that.
		if b.Names, err = conjureNames(ctx, needs); err == nil && b.Names != "" {
			needs, cannot, err = b.Look(ctx, name, wish, there)
		}
	}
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

// conjureNames asks whether the model may see which files are in the folders
// that it probably means.
func conjureNames(ctx context.Context, n conjure.Needs) (string, error) {
	var places []string
	for _, at := range conjureNamesakes(n) {
		// The real folder, if a link leads to it: that is what gets listed.
		if dir, err := conjure.Place(at, conjureKeep()...); err == nil && !slices.Contains(places, dir) {
			places = append(places, dir)
		}
	}
	if len(places) == 0 {
		return "", nil
	}
	conjureSay("\nYour model does not know which files to look for. It would see the names of files and folders in these places, and no text:\n")
	for _, at := range places {
		conjureSay("  %s\n", conjureName(at))
	}
	yes, err := conjureYes("Show the names to " + conjureHost() + "?")
	if err != nil || !yes {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var b strings.Builder
	for _, at := range places {
		if names, err := conjure.Names(ctx, at, conjureKeep()...); err == nil && names != "" {
			_, _ = fmt.Fprintf(&b, "In %s:\n%s", filepath.ToSlash(at), names)
		}
	}
	return b.String(), nil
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
