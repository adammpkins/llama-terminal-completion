package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// Conjured commands that write files: how changes are shown, approved, made and
// undone. What a command may write is decided in internal/conjure.

// conjureSees reports whether the user sees what is shown before a question.
var conjureSees = func() bool {
	fd := os.Stderr.Fd()
	return conjureTerminal() && (isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd))
}

// conjureMaxShown is how many lines of changes are shown at first.
const conjureMaxShown = 150

// conjurePrintsNote is for a command that reads files: "sort the lines of the
// file" can mean either kind.
const conjurePrintsNote = "It will print its result and leave files as they are. If it should change them, stop and ask again with \"in place\".\n"

const conjureWritesNote = "This command WRITES FILES. It can change files that you name, and make new ones next to them or in a folder that you name.\nEach time it shows you the changes and asks first. lt conjure undo takes them back.\n"

func init() {
	list := false
	undo := &cobra.Command{
		Use: "undo [number]", Short: "Take back what a conjured command changed in your files", Args: cobra.MaximumNArgs(1),
		Long: `Take back what a conjured command changed in your files.

Without a number it takes back the last change. --list shows the changes that can
be taken back; the last one is number 1. Files that were changed again since then
are never touched.`,
		RunE: func(_ *cobra.Command, args []string) error {
			n := 1
			if len(args) == 1 {
				var err error
				if n, err = strconv.Atoi(args[0]); err != nil || n < 1 {
					return fmt.Errorf("%q is not a number of lt conjure undo --list", args[0])
				}
			}
			return conjureUndo(n, list)
		},
	}
	undo.Flags().BoolVarP(&list, "list", "l", false, "list the changes that can be taken back")
	conjureCmd.AddCommand(undo)
}

func conjureUndoStore() conjure.Undo {
	return conjure.Undo{Dir: filepath.Join(filepath.Dir(conjureStore().Dir), "conjure-undo")}
}

// conjureRunWrite runs a command that writes. Nothing changes without a yes.
func conjureRunWrite(r conjure.Recipe, code string, args []string, stdin string, yes bool) error {
	fail := func(format string, a ...any) error {
		conjureSay("%s: %s\n", r.Name, fmt.Sprintf(format, a...))
		conjureExit(1)
		return nil
	}
	out, changes, err := conjure.RunWrite(context.Background(), code, args, stdin, conjure.Disk{Keep: filepath.Dir(conjureStore().Dir)})
	if err != nil {
		return fail("%s\nusage: %s\nNothing was changed.", cleanLine(err.Error()), cleanLine(r.Usage))
	}
	if len(changes) == 0 {
		conjureSay("%s: no file needs a change.\n", r.Name)
		return conjurePrint(out)
	}
	if !yes {
		if !conjureSees() {
			return fail("it would write files, and nobody can approve that here. Nothing was changed.\n%sRun it in a terminal, or approve in advance with: lt conjure run --yes %s ...", conjureSummary(changes), r.Name)
		}
		ok, err := conjureApprove(changes)
		if err != nil || !ok {
			return fail("nothing was changed.")
		}
	}
	if yes {
		for _, c := range changes {
			if conjureElsewhere(c) {
				return fail("%s: a link leads there. Name the real place, or run it without --yes. Nothing was changed.", conjureWhere(c))
			}
		}
	}
	line := r.Name
	for _, a := range args {
		line += " " + a
	}
	// Ctrl+C must not stop it between two files.
	hold := make(chan os.Signal, 1)
	signal.Notify(hold, os.Interrupt)
	err = conjure.Apply(changes, line, conjureUndoStore())
	signal.Stop(hold)
	if errors.Is(err, conjure.ErrHalf) {
		return fail("%s\nSome files were changed. Try: lt conjure undo", strings.TrimSpace(clean(err.Error())))
	}
	if err != nil {
		return fail("%s\nNothing was changed.", strings.TrimSpace(clean(err.Error())))
	}
	if yes {
		conjureSay("%s", conjureSummary(changes))
	}
	conjureSay("%s. To take it back: lt conjure undo\n", conjureCount(changes))
	return conjurePrint(out)
}

// conjurePrint writes the output of a command.
func conjurePrint(out string) error {
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if isTerminalOutput() || isatty.IsCygwinTerminal(os.Stdout.Fd()) {
		// Escape sequences in the data must not reach the terminal.
		out = shellrun.Visible(out)
	}
	_, err := io.WriteString(os.Stdout, out)
	return err
}

// conjureApprove shows the changes and asks. A long list is cut, and the user is
// told so and can ask for the rest.
func conjureApprove(changes []conjure.Change) (bool, error) {
	lines := strings.Split(conjureDiff(changes), "\n")
	cut := len(lines) > conjureMaxShown
	if cut {
		conjureSay("%s\n... %d more lines\n", strings.Join(lines[:conjureMaxShown], "\n"), len(lines)-conjureMaxShown)
	} else {
		conjureSay("%s\n", strings.Join(lines, "\n"))
	}
	conjureSay("\n%s", conjureSummary(changes))
	for {
		prompt := "Write this? [y/N] "
		if cut {
			prompt = "Write this? [y/N, a = show all of it first] "
		}
		answer, err := conjureLine(prompt)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "y", "yes":
			return true, nil
		case "a", "all":
			if cut {
				conjureSay("%s\n", strings.Join(lines, "\n"))
				cut = false
				continue
			}
		}
		return false, nil
	}
}

// conjureName shows the name of a file so that it cannot pass for another one.
func conjureName(name string) string {
	if cleanLine(name) != name {
		return strconv.Quote(name)
	}
	return name
}

// conjureWhere is the name of a changed file, with its real place when a link in
// the path leads somewhere else.
func conjureWhere(c conjure.Change) string {
	name := conjureName(filepath.Clean(c.Name)) // "a/b/.." would pass for b
	if conjureElsewhere(c) {
		name += " (really " + conjureName(c.Path) + ")"
	}
	return name
}

// conjureElsewhere reports whether a link in the name of a changed file leads to
// another folder. That the current folder itself is reached through a link, or
// that a system has one at the top, such as /tmp on a Mac, is no news.
func conjureElsewhere(c conjure.Change) bool {
	abs, err := filepath.Abs(c.Name)
	if err != nil || c.Path == "" || strings.EqualFold(abs, c.Path) {
		return false
	}
	start, rest := "", c.Name
	if !filepath.IsAbs(c.Name) {
		start, err = os.Getwd()
	} else {
		root := filepath.VolumeName(abs) + string(filepath.Separator)
		first, below, _ := strings.Cut(strings.TrimPrefix(abs, root), string(filepath.Separator))
		start, rest = filepath.Join(root, first), below
	}
	if err != nil {
		return true
	}
	start, err = filepath.EvalSymlinks(start)
	return err != nil || !strings.EqualFold(filepath.Join(start, rest), c.Path)
}

func conjureDiff(changes []conjure.Change) string {
	th := plainTheme(os.Stderr)
	var b strings.Builder
	for _, c := range changes {
		kind := "Change"
		if !c.Exists {
			kind = "New file"
		}
		b.WriteString("\n" + kind + " " + conjureWhere(c) + "\n")
		hs := hunks.Diff(c.Old, c.New, 3)
		for i, h := range hs {
			b.WriteString(renderHunk(th, conjureSpaces(h), i+1, len(hs), 0) + "\n")
		}
		if c.New == "" && !c.Exists {
			b.WriteString("(empty)\n")
		}
	}
	text := strings.TrimSuffix(b.String(), "\n")
	if th.profile <= colorprofile.NoTTY {
		text = ansi.Strip(text)
	}
	return text
}

// conjureSpaces makes blanks visible in a hunk that changes nothing else.
func conjureSpaces(h hunks.Hunk) hunks.Hunk {
	var added, removed strings.Builder
	for _, l := range h.Lines {
		switch l.Op {
		case '+':
			added.WriteString(l.Text)
		case '-':
			removed.WriteString(l.Text)
		}
	}
	bare := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if added.String() == removed.String() || bare(added.String()) != bare(removed.String()) {
		return h
	}
	h.Lines = slices.Clone(h.Lines)
	for i, l := range h.Lines {
		if l.Op != ' ' {
			h.Lines[i].Text = strings.NewReplacer("\t", "→   ", " ", "·").Replace(l.Text)
		}
	}
	return h
}

// conjureSummary has a line for every file.
func conjureSummary(changes []conjure.Change) string {
	var b strings.Builder
	for i, c := range changes {
		if i == 40 && len(changes) > 45 {
			_, _ = fmt.Fprintf(&b, "  ... and %d more files\n", len(changes)-i)
			break
		}
		added, removed := 0, 0
		for _, h := range hunks.Diff(c.Old, c.New, 0) {
			added += h.NewLines
			removed += h.OldLines
		}
		switch {
		case !c.Exists:
			_, _ = fmt.Fprintf(&b, "  new      %s  +%d\n", conjureWhere(c), added)
		case strings.TrimSpace(c.New) == "":
			_, _ = fmt.Fprintf(&b, "  EMPTIES  %s  -%d\n", conjureWhere(c), removed)
		default:
			_, _ = fmt.Fprintf(&b, "  changes  %s  +%d -%d\n", conjureWhere(c), added, removed)
		}
	}
	return b.String()
}

func conjureCount(changes []conjure.Change) string {
	made := 0
	for _, c := range changes {
		if !c.Exists {
			made++
		}
	}
	return conjureCounts(len(changes)-made, made)
}

func conjureCounts(changed, made int) string {
	files := func(n int) string {
		if n == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", n)
	}
	switch {
	case made == 0:
		return "Changed " + files(changed)
	case changed == 0:
		return "Made " + files(made)
	}
	return "Changed " + files(changed) + " and made " + files(made)
}

func conjureUndo(n int, list bool) error {
	u := conjureUndoStore()
	past, err := u.List()
	if err != nil {
		return err
	}
	if len(past) == 0 {
		fmt.Println("There is nothing to take back.")
		return nil
	}
	if list {
		conjurePast(past, 1)
		return nil
	}
	if n > len(past) {
		return fmt.Errorf("there are only %d changes to take back: lt conjure undo --list", len(past))
	}
	p := past[n-1]
	hold := make(chan os.Signal, 1)
	signal.Notify(hold, os.Interrupt)
	defer signal.Stop(hold)
	if err := u.Restore(p); err != nil {
		what := "Nothing was changed."
		if errors.Is(err, conjure.ErrHalf) {
			what = "Some files were changed."
		}
		return fmt.Errorf("cannot take back %s: %s. %s Others: lt conjure undo --list", cleanLine(p.Command), strings.TrimSpace(clean(err.Error())), what)
	}
	fmt.Printf("Took back: %s\n", cleanLine(p.Command))
	for _, f := range p.Files {
		what := "restored"
		if f.Made {
			what = "deleted "
		}
		fmt.Printf("  %s %s\n", what, conjureName(f.Path))
	}
	if rest := slices.Delete(past, n-1, n); len(rest) > 0 {
		fmt.Println("Can be taken back too, with lt conjure undo <number>:")
		conjurePast(rest[:min(len(rest), 5)], 1)
	}
	return nil
}

func conjurePast(past []conjure.Past, from int) {
	for i, p := range past {
		made := 0
		for _, f := range p.Files {
			if f.Made {
				made++
			}
		}
		line := []rune(cleanLine(p.Command))
		if len(line) > 60 {
			line = append(line[:59], '…')
		}
		fmt.Printf("%3d  %s  %s  (%s)\n", from+i, p.When.Local().Format("2006-01-02 15:04"), string(line), conjureCounts(len(p.Files)-made, made))
	}
}

// conjureFilesGiven shows the files that a use changes or makes.
func conjureFilesGiven(e conjure.Example, changes map[string]string) string {
	if len(changes) == 0 {
		return "   (no file changes)\n"
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		text, label := changes[name], conjureName(name)
		if _, was := conjureSampleFile(e, name); !was {
			label += " (new)"
		}
		show := text
		switch {
		case text == "":
			show = "(empty)"
		case strings.TrimSpace(text) == "":
			show = strconv.Quote(text)
		}
		b.WriteString(conjureText(label, show))
		if text != "" && !strings.HasSuffix(text, "\n") {
			b.WriteString("          (no line break at the end)\n")
		}
	}
	return b.String()
}

func conjureSampleFile(e conjure.Example, name string) (string, bool) {
	for n, text := range e.Files {
		if filepath.Clean(n) == filepath.Clean(name) {
			return text, true
		}
	}
	return "", false
}

// conjureResult shows what came out of a use: the text, and the files.
func conjureResult(label string, e conjure.Example, writes bool) string {
	text := e.Gives
	if !writes {
		if strings.TrimSpace(text) == "" {
			text = "(nothing)"
		}
		return conjureText(label, text)
	}
	out := ""
	if strings.TrimSpace(text) != "" {
		out = conjureText(label, text)
	}
	return out + "   " + label + " these files:\n" + conjureFilesGiven(e, e.Changes)
}

// conjureCorrectFiles asks what the files should be after a use. other is the
// result of a second version, or nil. ok is false when nothing was corrected.
func conjureCorrectFiles(e conjure.Example, other *conjure.Example) (fixed conjure.Example, ok bool, err error) {
	names := slices.Sorted(maps.Keys(e.Files))
	for n := range e.Changes {
		if _, was := conjureSampleFile(e, n); !was {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	prompt := "Which file is wrong? (its name: " + cleanLine(strings.Join(names, ", ")) + "; or - for the text it prints"
	if other != nil {
		prompt += "; just Enter for the other result"
	}
	prompt += ") "
	for first := true; ; first = false {
		if !first {
			prompt = "Another file that is wrong? (just Enter for no) "
		}
		name, err := conjureLine(prompt)
		if err != nil {
			return e, false, err
		}
		switch name {
		case "":
			if first && other != nil {
				return *other, true, nil
			}
			return e, ok, nil
		case "-":
			text, err := conjureLine(`What should it print? (\n for a new line) `)
			if err != nil {
				return e, false, err
			}
			e.Gives, ok = strings.ReplaceAll(text, `\n`, "\n"), true
			continue
		}
		_, was := conjureSampleFile(e, name)
		_, now := e.Changes[name]
		if !was && !now {
			if make, err := conjureYes("There is no " + conjureName(name) + " here. Should the command make it?"); err != nil {
				return e, false, err
			} else if !make {
				continue
			}
		}
		text, err := conjureLine("What should " + conjureName(name) + ` hold afterwards? (\n for a new line, - if it should stay as it was) `)
		if err != nil {
			return e, false, err
		}
		ok = true
		if text == "-" {
			e.Changes = maps.Clone(e.Changes)
			delete(e.Changes, name)
			continue
		}
		e.Expect(name, strings.ReplaceAll(text, `\n`, "\n"))
	}
}
