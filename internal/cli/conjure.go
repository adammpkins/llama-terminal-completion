package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// lt conjure: small commands that do not exist until someone needs them. The
// questions go to standard error, so that a command's output can be piped.

// Package-level so tests can replace them.
var (
	conjureIn       = bufio.NewReader(os.Stdin)
	conjureTerminal = func() bool {
		// Not every character device is a terminal: /dev/null is one too.
		fd := os.Stdin.Fd()
		return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
	}
	// conjureShown reports whether a question can be seen and what follows it
	// too: not inside $(...), in a pipeline, or with errors thrown away.
	conjureShown = func() bool {
		for _, f := range []*os.File{os.Stdout, os.Stderr} {
			if !isatty.IsTerminal(f.Fd()) && !isatty.IsCygwinTerminal(f.Fd()) {
				return false
			}
		}
		return true
	}
	conjurePrograms = conjure.Programs
	conjureFinder   = conjure.Finder{
		Look: func(p string) bool { _, err := exec.LookPath(p); return err == nil },
		Exec: func(ctx context.Context, name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, name, args...).Output()
			return string(out), err
		},
	}
	conjureAsk  = askConjureModel
	conjureExit = os.Exit
)

const (
	// conjureMaxInput is the most that a command reads from one place.
	conjureMaxInput = 64 << 20
	exitNotFound    = 127 // what shells use for a command they cannot find
)

var conjureCmd = &cobra.Command{
	Use:   "conjure <name> [what it should do]",
	Short: "Make a small command that does not exist yet (experimental)",
	Long: `Make a small command that does not exist yet (experimental).

Your model writes the command, lt tries it on a few inputs, and you say whether
the results are right. From then on it runs at once, without a model and without
the network. Show lt the text that it is for, with a pipe or --sample: then the
model knows what it looks like, and the first result you check is a real one.
lt offers a file of the folder you are in when what you ask for is about one. A
sample's first lines go to your model; the sample is not saved.

A command gets text and the files you name, and answers with text. If it has to
find things by itself, such as "list my installed games", lt shows you which
folders it would look into and which program it would run, word for word, and
asks first. It has no way to anything else, and never to the network. It writes
files only if you asked for a command that does, and then shows you every change
and asks first.

lt looks for an existing program first and tells you how to install it instead.
After it saved a new command, it asks whether you want to submit the recipe to
the public shelf. Nothing is sent without your yes.

Examples:
  lt conjure slug "turn each line into a web address part: Crème Brûlée -> creme-brulee"
  echo "Hello World" | lt conjure run slug
  cat films.csv | lt conjure biggest "the Path of the row with the largest GB"
  lt conjure big "the ten biggest files in this folder and below"
  lt conjure fix slug "keep dots"
  lt conjure search csv      # find a shared recipe instead of making one
  lt conjure sortfile "sort the lines of the file in place"
  lt conjure undo            # take back what a command changed in your files
  lt conjure hook bash       # offer to make any command your shell does not know`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		saved, err := conjureNew(cmd.Context(), args[0], strings.Join(args[1:], " "))
		if saved {
			conjureSay("Use it:  lt conjure run %s\nTo type just %s, set up your shell once: lt conjure hook --help\n", args[0], args[0])
			conjureOfferShare(cmd.Context(), args[0])
		}
		return err
	},
}

func init() {
	run := &cobra.Command{
		Use: "run [--yes] <name> [arguments]", Short: "Run a conjured command (--yes: write files without asking)", DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			yes := len(args) > 0 && args[0] == "--yes"
			if yes {
				args = args[1:]
			}
			if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
				return cmd.Help()
			}
			return conjureRun(args[0], args[1:], yes)
		},
	}
	missing := &cobra.Command{
		Use: "missing <name> [arguments]", Short: "What the shell hook calls for a command it does not know", Hidden: true, DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errors.New("no command name")
			}
			rest, err := conjureHookArgs(args[1:])
			if err != nil {
				return err
			}
			return conjureMissing(cmd.Context(), args[0], rest)
		},
	}
	conjureCmd.AddCommand(run, missing,
		&cobra.Command{Use: "list", Short: "List the conjured commands", Args: cobra.NoArgs, RunE: runConjureList},
		&cobra.Command{Use: "show <name>", Short: "Print the recipe of a command, to read or to share", Args: cobra.ExactArgs(1), RunE: runConjureShow},
		&cobra.Command{Use: "remove <name>", Short: "Delete a conjured command", Args: cobra.ExactArgs(1), RunE: runConjureRemove},
		&cobra.Command{
			Use: "fix <name> [what is wrong]", Short: "Correct a command; everything that was right must stay right", Args: cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return conjureFix(cmd.Context(), args[0], strings.Join(args[1:], " "))
			},
		},
		&cobra.Command{
			Use: "add <name|recipe.yaml>", Short: "Build a command from a shared recipe, by name or from a file", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error { return conjureAdd(cmd.Context(), args[0]) },
		},
		&cobra.Command{Use: "search [words]", Short: "Search the shared recipes", RunE: runConjureSearch},
		&cobra.Command{Use: "share <name>", Short: "Print a recipe for the shared repository; it sends nothing", Args: cobra.ExactArgs(1), RunE: runConjureShare},
		&cobra.Command{
			Use: "hook {bash|zsh|fish|powershell}", Short: "Print the shell setup that runs and offers conjured commands", Args: cobra.ExactArgs(1),
			Long: `Print the shell setup that runs conjured commands by their name and offers to
make the ones that do not exist. Add one line to your shell's start file:

  bash        eval "$(lt conjure hook bash)"                              # ~/.bashrc
  zsh         eval "$(lt conjure hook zsh)"                               # ~/.zshrc
  fish        lt conjure hook fish | source                               # config.fish
  PowerShell  lt conjure hook powershell | Out-String | Invoke-Expression # $PROFILE

In bash, zsh and fish a "command not found" handler that you already have is
still called for what lt has nothing to say about. In PowerShell it is replaced.
For cmd.exe, scripts and editors, see lt conjure link.`,
			RunE: runConjureHook,
		},
	)
	for _, c := range conjureCmd.Commands() {
		if c.Name() == "fix" {
			c.Flags().StringVar(&conjureSamplePath, "sample", "", "File with real text to try it on")
		}
	}
	conjureCmd.Flags().StringVar(&conjureSamplePath, "sample", "", "File with real text to try it on")
	rootCmd.AddCommand(conjureCmd)
}

func conjureStore() conjure.Store {
	return conjure.Store{Dir: filepath.Join(filepath.Dir(getConversationsDir()), "commands")}
}

// conjureNoThinking is the model that got no answer done while it was allowed
// to think. It is not asked that way again: that takes minutes on a small
// computer, for every question. It is also kept in a file for the next command.
var conjureNoThinking string

func conjureNoThinkingFile() string {
	return filepath.Join(filepath.Dir(conjureStore().Dir), "conjure-no-thinking")
}

func askConjureModel(ctx context.Context, messages []client.ChatMessage) (string, error) {
	c := client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model)
	limit := max(cfg.MaxTokens, 8000)
	// Streamed, because some servers end a long answer that is not.
	ask := func(limit int, effort string) (*client.StreamResult, error) {
		return c.ChatCompletionStreamWithOptions(messages, client.CompletionOptions{
			MaxTokens: limit, Temperature: 0.2, ReasoningEffort: effort, Context: ctx,
		}, nil)
	}
	whole := func(r *client.StreamResult) bool {
		return strings.TrimSpace(r.Content) != "" && r.FinishReason != "length"
	}
	first, this := "", cfg.BaseURL+" "+cfg.Model
	if conjureNoThinking == "" {
		kept, _ := os.ReadFile(conjureNoThinkingFile())
		conjureNoThinking = strings.TrimSpace(string(kept))
	}
	if conjureNoThinking == this {
		first = "none"
	}
	r, err := ask(limit, first)
	if err != nil {
		return "", err
	}
	if !whole(r) && first == "" {
		// Some models think until nothing is left for the answer: the second
		// try goes without thinking, or with more room where that is refused.
		r, err = ask(limit, "none")
		if err == nil && whole(r) {
			conjureNoThinking = this
			_ = os.WriteFile(conjureNoThinkingFile(), []byte(this+"\n"), 0o600) // without it only slower
		}
		if err != nil && ctx.Err() == nil {
			r, err = ask(3*limit, "")
		}
		if err != nil {
			return "", err
		}
	}
	if !whole(r) {
		return "", errors.New("the model did not finish its answer; it may think for too long, so try another model")
	}
	return r.Content, nil
}

func conjureSay(format string, args ...any) { _, _ = fmt.Fprintf(os.Stderr, format, args...) }

// conjureLine asks for one line. The end of the input is an error, so that
// nothing is approved by accident.
func conjureLine(prompt string) (string, error) {
	conjureSay("%s", prompt)
	line, err := conjureReadLine()
	if errors.Is(err, errConjureInterrupted) {
		conjureSay("\n")
		return "", err
	}
	if err != nil && line == "" {
		return "", errors.New("stopped: no answer")
	}
	return strings.TrimSpace(line), nil
}

var errConjureInterrupted = errors.New("stopped")

// conjureReadLine reads one line of answer and also ends on Ctrl+C. While a model
// or a program is being asked, Ctrl+C only cancels that: without this, a
// question would go on waiting and take the next line that the user types.
func conjureReadLine() (string, error) {
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)
	type answer struct {
		line string
		err  error
	}
	got := make(chan answer, 1)
	in := conjureIn
	go func() {
		line, err := in.ReadString('\n')
		got <- answer{line, err}
	}()
	select {
	case <-interrupted:
		return "", errConjureInterrupted
	case a := <-got:
		return a.line, a.err
	}
}

func conjureYes(prompt string) (bool, error) {
	a, err := conjureLine(prompt + " [y/N] ")
	a = strings.ToLower(a)
	return a == "y" || a == "yes", err
}

// errConjureStopped ends a flow that the user declined.
var errConjureStopped = errors.New("nothing was saved")

// conjureNew makes a command. It reports whether one was saved: when the user
// is better served by an existing program there is no error and no command.
func conjureNew(ctx context.Context, name, wish string) (bool, error) {
	if err := conjure.ValidName(name); err != nil {
		return false, err
	}
	given, err := conjureGiven("lt conjure")
	if err != nil {
		return false, err
	}
	store := conjureStore()
	if store.Has(name) {
		return false, fmt.Errorf("you already have %s: change it with lt conjure fix %s, or delete it with lt conjure remove %s", name, name, name)
	}
	installed := conjurePrograms()
	if slices.Contains(installed, name) {
		return false, fmt.Errorf("%s is already a command on this computer; choose another name", name)
	}
	if slices.Contains(shellBuiltins, name) {
		// Reserved, but perhaps not installed: say where it comes from.
		more := ""
		if p, err := conjureFinder.Package(ctx, name); err == nil && p != nil && !p.Guess {
			more = ". To install it: " + p.Install
		}
		return false, fmt.Errorf("%s is the name of a well-known program or shell command; choose another name%s", name, more)
	}
	programs := append(installed, shellBuiltins...)
	if known := conjure.Typo(name, programs); known != "" {
		if ok, err := conjureYes(fmt.Sprintf("Did you mean %s? Make a new command %s anyway?", known, name)); err != nil || !ok {
			return false, err
		}
	}
	if wish == "" {
		if wish, err = conjureLine("What should " + name + " do? "); err != nil {
			return false, err
		}
		if wish == "" {
			return false, errConjureStopped
		}
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	if ok, err := conjureInstead(ctx, name, nil, nil); err != nil || !ok {
		return false, err
	}
	if e, ok := registryOffer(ctx, name); ok {
		conjureSay("There is a shared recipe %s: %s\n", name, cleanLine(e.About))
		use, err := conjureYes("Use that one?")
		if err != nil {
			return false, err
		}
		if use {
			reg, _ := conjureRegistry()
			r, err := reg.Recipe(ctx, name)
			if err != nil {
				return false, err
			}
			return conjureAddRecipe(ctx, r)
		}
	}
	b := conjure.Builder{Ask: conjureAsk}
	var grant conjure.Grant
	looked := 0
	look := func(more string) error {
		looked++
		grant, err = conjureLook(ctx, &b, name, wish+more)
		return err
	}
	looks := false
	if given == nil {
		if looks, err = b.Classify(ctx, wish); err != nil {
			return false, err
		}
	}
	if looks {
		if err := look(""); err != nil {
			return false, err
		}
	} else if b.Sample, err = conjureSample(given, wish); err != nil {
		return false, err
	}
	var plan conjure.Plan
	for {
		conjureSay("Planning it with %s ...\n", cleanLine(cfg.Model))
		if plan, err = b.Plan(ctx, name, wish); err != nil {
			return false, err
		}
		if plan.Looks {
			if err := look(""); err != nil {
				return false, err
			}
			continue
		}
		if plan.Cannot != "" && looked == 1 {
			// It looked in the wrong place. The user is asked about the next one too.
			conjureSay("That was not enough: %s\n", cleanLine(plan.Cannot))
			if err := look("\n(Tried before, and not enough: " + b.Needs.String() + ". " + plan.Cannot + ")"); err != nil {
				return false, err
			}
			continue
		}
		if plan.Cannot != "" {
			return false, fmt.Errorf("lt cannot make this: %s.\nThe agent can run programs and look around, and asks first. Try: %s",
				strings.TrimRight(cleanLine(plan.Cannot), "."), conjureAgentLine(wish))
		}
		if plan.Expects == "" {
			break
		}
		really, err := conjureExpects(plan.Expects)
		if err != nil {
			return false, err
		}
		if really == "" {
			plan.About += "\n" + plan.Expects
			break
		}
		wish += "\n" + really
	}
	for _, other := range plan.Existing {
		if other == name || conjure.ValidName(other) != nil {
			continue
		}
		if ok, err := conjureInstead(ctx, other, programs, func(p *conjure.Package) bool {
			return p.About != "" && b.Fits(ctx, wish, other, cleanLine(p.Name+", from "+p.Publisher+": "+p.About))
		}); err != nil || !ok {
			return false, err
		}
	}
	r := conjure.Recipe{Name: name, Usage: conjureUsage(name, plan.Usage), About: plan.About, Writes: plan.Writes, Needs: b.Needs}
	if r.Writes {
		conjureSay("%s", conjureWritesNote)
		if ok, err := conjureYes("Make a command that writes files?"); err != nil || !ok {
			return false, err
		}
	} else if slices.ContainsFunc(plan.Uses, func(e conjure.Example) bool { return len(e.Files) > 0 }) {
		conjureSay("%s", conjurePrintsNote)
	}
	saved, err := conjureShape(ctx, b, store, r, plan.Uses, nil, "", "")
	if saved && !r.Needs.Empty() {
		err = store.SaveGrant(name, grant)
	}
	return saved, err
}

// conjureAgentLine is the command that gives wish to the agent. A wish that a
// shell could read in its own way is left for the user to type.
func conjureAgentLine(wish string) string {
	wish = cleanLine(wish)
	if strings.ContainsAny(wish, "\"$`\\!%") {
		wish = "..."
	}
	return `lt agent "` + wish + `"`
}

// conjureUsage makes sure that a usage line starts with the name.
func conjureUsage(name, usage string) string {
	usage = cleanLine(usage)
	if first, _, _ := strings.Cut(usage, " "); first != name {
		return name
	}
	return usage
}

// conjureInstead looks for a program that does the job already. It reports
// whether to go on with a new command. A program that fits says no to is not
// shown: it only has the same name as the one that the model meant.
func conjureInstead(ctx context.Context, name string, installed []string, fits func(*conjure.Package) bool) (bool, error) {
	if slices.Contains(installed, name) {
		return conjureYes(fmt.Sprintf("You already have %s, which may do this. Make your own anyway?", name))
	}
	p, err := conjureFinder.Package(ctx, name)
	if err != nil {
		conjureSay("Could not check whether %s is an existing program: %s\n", name, cleanLine(err.Error()))
		return true, nil
	}
	if p == nil || fits != nil && !fits(p) {
		return true, nil
	}
	if p.Guess {
		conjureSay("There is a package named %s, from %s. lt cannot tell whether it has a command %s.\n", cleanLine(p.Name), cleanLine(p.Publisher), name)
	} else {
		conjureSay("There is a program for the command %s: %s, from %s.\n", name, cleanLine(p.Name), cleanLine(p.Publisher))
	}
	if p.About != "" {
		conjureSay("  %s\n", cleanLine(p.About))
	}
	conjureSay("  Install it with:  %s\n", p.Install)
	return conjureYes("Make your own anyway?")
}

// conjureShape builds r, shows what it gives, and lets the user correct it
// until it is right. before has the approved results of an earlier version: the
// ones that are still the same are not shown again.
func conjureShape(ctx context.Context, b conjure.Builder, store conjure.Store, r conjure.Recipe, uses, before []conjure.Example, code, change string) (bool, error) {
	unsure := false
	b.Unsure = func() { unsure = true }
	save := func() (bool, error) {
		if r.Writes && !slices.ContainsFunc(r.Examples, func(e conjure.Example) bool { return len(e.Changes) > 0 }) {
			return false, errors.New("none of the results changes a file, so nobody has seen that it writes the right thing; nothing was saved")
		}
		if err := store.Save(r, code); err != nil {
			return false, err
		}
		conjureSay("Saved.\n")
		conjureRelink(r.Name)
		return true, nil
	}
	approved := false // every result, before the code gave them all
	for {
		conjureSay("Writing and testing it ...\n")
		var next string
		var results []conjure.Result
		var err error
		if code == "" && len(r.Examples) == 0 {
			next, results, err = b.Draft(ctx, r, uses)
			uses = nil
			for _, res := range results {
				uses = append(uses, res.Example)
			}
		} else {
			next, results, err = b.Build(ctx, r, uses, code, change)
		}
		if err != nil {
			return false, conjureFailed(err)
		}
		code, change = next, ""
		conjureSay("\n%s\n  %s\n", cleanLine(r.Usage), strings.ReplaceAll(strings.TrimSpace(clean(r.About)), "\n", "\n  "))
		var kept []conjure.Example
		results = slices.DeleteFunc(results, func(res conjure.Result) bool {
			i := conjureFind(before, res.Example)
			if i < 0 || res.Err != nil || !res.SameResult(before[i]) {
				return false
			}
			kept = append(kept, before[i])
			return true
		})
		for n, res := range results {
			conjureSay("\n%d  %s\n%s", n+1, conjureUse(r.Name, res.Example), conjureGives(res, r.Writes))
			if res.Real && res.Err == nil && !r.Writes && strings.TrimSpace(res.Gives) == "" {
				what := "for your own text"
				if res.Live != nil {
					what = "for what is on your computer"
				}
				conjureSay("   Look closely: it gives nothing %s.\n", what)
			}
			if i := conjureFind(before, res.Example); i >= 0 {
				conjureSay("%s", conjureResult("before", before[i], r.Writes))
			}
		}
		if approved && len(results) == 0 {
			r.Examples = append(r.Examples, kept...)
			return save()
		}
		approved = false
		if len(kept) > 0 {
			conjureSay("\nExamples that give the same as before: %d\n", len(kept))
		}
		if unsure {
			conjureSay("\nThis model seems unsure here. %s\n", conjureOtherModel())
			unsure = false
		}
		again := false
		for !again {
			prompt := "\nIs this right? [y = keep it, t = tell what is wrong, n = stop] "
			if len(results) > 0 {
				prompt = "\nAre these right? [y = keep it, a number = correct that result, t = tell what is wrong, n = stop] "
			}
			answer, err := conjureLine(prompt)
			if err != nil {
				return false, err
			}
			switch n, nerr := strconv.Atoi(answer); {
			case strings.EqualFold(answer, "y"):
				right, rebuild, wrong, err := conjureSettle(results)
				if err != nil {
					return false, err
				}
				if len(r.Examples)+len(kept)+len(right) == 0 {
					conjureSay("Nothing is left to keep: every one of them failed or was left out.\n")
					continue
				}
				r.Examples = slices.Concat(r.Examples, kept, right)
				if !rebuild {
					return save()
				}
				// The code does not give all of that yet. Once it does, there is
				// nothing left to ask.
				change = wrong
				uses = slices.DeleteFunc(slices.Clone(uses), func(e conjure.Example) bool {
					return !e.Real && slices.ContainsFunc(results, func(res conjure.Result) bool { return sameUse(e, res.Example) })
				})
				approved, again = true, true
			case strings.EqualFold(answer, "n"):
				return false, errConjureStopped
			case strings.EqualFold(answer, "t"):
				wrong, err := conjureLine("What is wrong? ")
				if err != nil {
					return false, err
				}
				if wrong != "" {
					r.About += "\n" + wrong
					change = wrong
					again = true
				}
			case nerr == nil && n >= 1 && n <= len(results):
				other := results[n-1].Other
				if r.Writes && results[n-1].Real {
					conjureSay("That is your own text, which is not kept in the recipe: type t and say what is wrong.\n")
					continue
				}
				if r.Writes {
					var second *conjure.Example
					if other != nil {
						e := results[n-1].Example
						e.Gives, e.Changes = *other, results[n-1].OtherChanges
						second = &e
					}
					fixed, ok, err := conjureCorrectFiles(results[n-1].Example, second)
					if err != nil {
						return false, err
					}
					if !ok {
						continue
					}
					r.Examples = append(r.Examples, fixed)
					uses = slices.DeleteFunc(slices.Clone(uses), func(e conjure.Example) bool { return sameUse(e, fixed) })
					again = true
					continue
				}
				prompt := `What should it give? (\n for a new line) `
				if other != nil {
					prompt = `What should it give? (\n for a new line, just Enter for the other result) `
				}
				want, err := conjureLine(prompt)
				if err != nil {
					return false, err
				}
				fixed := results[n-1].Example
				fixed.Gives = strings.ReplaceAll(want, `\n`, "\n")
				if want == "" && other != nil {
					fixed.Gives = *other
				}
				if again = true; fixed.Real {
					change = conjureOwnTextWrong(results[n-1].Gives, fixed.Gives)
					continue
				}
				r.Examples = append(r.Examples, fixed)
				uses = slices.DeleteFunc(slices.Clone(uses), func(e conjure.Example) bool { return sameUse(e, fixed) })
			}
		}
	}
}

// conjureSettle gives the examples that the user approves with y. Where two
// versions disagree at least one is wrong, and y alone does not say which. It
// also reports whether one of them is not what the code gives now, and what is
// wrong about the result for the user's own text, which is no example to keep.
func conjureSettle(results []conjure.Result) (right []conjure.Example, rebuild bool, wrong string, err error) {
	for i, res := range results {
		answer := "1"
		if res.Other != nil {
			for answer = ""; !slices.Contains([]string{"1", "2", "s"}, answer); {
				answer, err = conjureLine(fmt.Sprintf(`Number %d: which is right? [1 = "gives", 2 = "or", s = leave this one out, n = stop] `, i+1))
				if err != nil {
					return nil, false, "", err
				}
				if answer = strings.ToLower(answer); answer == "n" {
					return nil, false, "", errConjureStopped
				}
			}
		}
		e := res.Example
		switch {
		case answer == "2":
			if e.Real {
				wrong = conjureOwnTextWrong(e.Gives, *res.Other)
			}
			e.Gives, e.Changes = *res.Other, res.OtherChanges
			rebuild = true
		case answer == "s", res.Err != nil: // a failure is no example of what to do
			continue
		}
		if !e.Real {
			right = append(right, e)
		}
	}
	return right, rebuild, wrong, nil
}

func sameUse(a, b conjure.Example) bool {
	return a.SameUse(b)
}

func conjureFind(list []conjure.Example, use conjure.Example) int {
	return slices.IndexFunc(list, func(e conjure.Example) bool { return sameUse(e, use) })
}

// conjureUse shows one use of a command the way one would type it.
func conjureUse(name string, e conjure.Example) string {
	line := name
	for _, a := range e.Args {
		if a == "" || strings.ContainsAny(a, " \t\n\"'|&;<>()$`*?") {
			a = strconv.Quote(a)
		}
		line += " " + a
	}
	var b strings.Builder
	b.WriteString(cleanLine(line) + "\n")
	if e.Live != nil {
		return b.String() + fmt.Sprintf("   looks  | at %s", e.Live.Summary())
	}
	if e.Real {
		text, from := e.Stdin, "the text you gave"
		for _, a := range e.Args {
			if t, ok := e.Files[a]; ok { // the first file is the real one, others are made up
				text, from = t, "your file "+cleanLine(a)
				break
			}
		}
		size := "1 line"
		if n := strings.Count(strings.TrimRight(text, "\n"), "\n") + 1; n > 1 {
			size = fmt.Sprintf("%d lines", n)
		}
		return b.String() + fmt.Sprintf("   input  | %s (%s)", from, size)
	}
	if e.Stdin != "" {
		b.WriteString(conjureText("input", e.Stdin))
	}
	for _, f := range slices.Sorted(maps.Keys(e.Files)) {
		b.WriteString(conjureText(cleanLine(f), e.Files[f]))
	}
	for _, f := range e.Found {
		what := cleanLine(f.Name)
		if f.Size > 0 {
			what += fmt.Sprintf(", %d bytes", f.Size)
		}
		if f.Modified != "" {
			what += ", " + cleanLine(f.Modified)
		}
		b.WriteString(conjureText("finds", what))
		if f.Text != "" {
			b.WriteString(conjureText("", f.Text))
		}
	}
	for _, out := range e.Outputs {
		b.WriteString(conjureText("told", out))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func conjureGives(r conjure.Result, writes bool) string {
	out := conjureResult("gives", r.Example, writes)
	if r.Err != nil {
		out = conjureText("fails", r.Err.Error())
	}
	if r.Other != nil {
		other := r.Example
		other.Gives, other.Changes = *r.Other, r.OtherChanges
		out += conjureResult("or", other, writes) + "   Look closely: two versions of it do not agree here.\n"
	}
	return out
}

// conjureTextLines is how many lines of a text conjureText shows.
var conjureTextLines = 12

// conjureText shows text next to its label, with the special characters that
// could fool the reader made visible.
func conjureText(label, text string) string {
	lines := strings.Split(strings.TrimRight(clean(strings.ReplaceAll(text, "\r\n", "\n")), "\n"), "\n")
	if len(lines) > conjureTextLines {
		lines = append(lines[:conjureTextLines], fmt.Sprintf("... %d more lines", len(lines)-conjureTextLines))
	}
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			label = ""
		}
		_, _ = fmt.Fprintf(&b, "   %-6s | %s\n", label, l)
	}
	return b.String()
}

// conjureRun runs a saved command as a program of its own would: output on
// standard output, errors on standard error, exit code 1.
// yes approves in advance what it writes.
func conjureRun(name string, args []string, yes bool) error {
	r, code, err := conjureStore().Load(name)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("there is no conjured command %s; make it with: lt conjure %s", cleanLine(name), cleanLine(name))
	}
	if err != nil {
		return err
	}
	stdin := ""
	if !conjureTerminal() && conjureTakesInput(r, args) {
		b, err := readCapped(os.Stdin)
		if err != nil {
			return fmt.Errorf("standard input: %w", err)
		}
		stdin = conjureText8(string(b))
	}
	if r.Writes {
		return conjureRunWrite(r, code, args, stdin, yes)
	}
	call := conjure.Call{Args: args, Stdin: stdin, Read: conjureRead(args)}
	ctx := context.Background()
	if !r.Needs.Empty() {
		g, err := conjureGranted(r)
		if err != nil {
			conjureSay("%s: %s\n", r.Name, cleanLine(err.Error()))
			conjureExit(1)
			return nil
		}
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		call.Live = conjure.NewLive(ctx, g, conjureKeep()...)
	}
	out, err := conjure.Run(ctx, code, call)
	if call.Live != nil {
		for _, dir := range call.Live.Missing() {
			conjureSay("%s: left out, because it is not there now: %s\n", r.Name, cleanLine(dir))
		}
	}
	if err != nil {
		conjureSay("%s: %s\nusage: %s\n", r.Name, cleanLine(err.Error()), cleanLine(r.Usage))
		conjureExit(1)
		return nil
	}
	if out == "" && len(args) == 0 && conjureTerminal() && slices.ContainsFunc(r.Examples, func(e conjure.Example) bool { return e.Stdin != "" }) {
		conjureSay("%s got no text. Pipe some in:  <a command> | lt conjure run %s\n", r.Name, r.Name)
	}
	if out == "" && (stdin != "" || len(args) > 0 || call.Live != nil) && conjureShown() {
		conjureSay("(%s printed nothing)\n", r.Name)
	}
	return conjurePrint(out)
}

// conjureTakesInput reports whether to wait for standard input. A script or an
// editor may leave it open without ever writing to it, so a command that got its
// file, or that never reads any text, must not wait for it.
func conjureTakesInput(r conjure.Recipe, args []string) bool {
	if !r.Needs.Empty() && !slices.ContainsFunc(r.Examples, func(e conjure.Example) bool { return e.Stdin != "" }) {
		return false // it finds what it needs by itself
	}
	if len(args) == 0 || slices.Contains(args, "-") {
		return true
	}
	file := slices.ContainsFunc(args, func(a string) bool {
		info, err := os.Stat(a)
		return err == nil && info.Mode().IsRegular()
	})
	return slices.ContainsFunc(r.Examples, func(e conjure.Example) bool {
		return e.Stdin != "" && len(e.Args) > 0 && (len(e.Files) > 0) == file
	})
}

// conjureRead allows exactly the files that the user named: a command cannot
// reach any other, whatever its code tries.
func conjureRead(args []string) func(string) (string, error) {
	return func(name string) (string, error) {
		named := slices.ContainsFunc(args, func(a string) bool {
			_, value, _ := strings.Cut(a, "=")
			return name != "" && (a == name || value == name)
		})
		if !named {
			return "", fmt.Errorf("it may only read files that you name, and %q is not one", name)
		}
		info, err := os.Stat(name)
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("there is no file %s", name)
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a file", name)
		}
		f, err := os.Open(name)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		b, err := readCapped(f)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return string(b), nil
	}
}

func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, conjureMaxInput+1))
	if err == nil && len(b) > conjureMaxInput {
		err = fmt.Errorf("more than %d MB", conjureMaxInput>>20)
	}
	return b, err
}

// conjureMissing handles a command that the shell does not know.
func conjureMissing(ctx context.Context, name string, args []string) error {
	store := conjureStore()
	if store.Has(name) {
		return conjureRun(name, args, false)
	}
	// An earlier "command not found" handler of the shell takes over where lt
	// has nothing to say. See conjure_hook.go.
	earlier := os.Getenv("LT_CONJURE_EARLIER") != ""
	notFound := func(more string) error {
		if earlier && !strings.Contains(more, "Did you mean") {
			conjureExit(exitHandOver)
			return nil
		}
		conjureSay("%s: command not found%s\n", cleanLine(name), more)
		conjureExit(exitNotFound)
		return nil
	}
	if conjure.ValidName(name) != nil {
		return notFound("")
	}
	known := append(conjurePrograms(), shellBuiltins...)
	if recipes, err := store.List(); err == nil {
		for _, r := range recipes {
			known = append(known, r.Name)
		}
	}
	if k := conjure.Typo(name, known); k != "" {
		return notFound(". Did you mean " + k + "?")
	}
	if slices.Contains(shellBuiltins, name) {
		return notFound("") // lt never makes one of these, so it does not ask
	}
	if !conjureTerminal() || !conjureShown() || os.Getenv("LT_CONJURE_NOASK") != "" {
		return notFound(". lt can make it: lt conjure " + name)
	}
	conjureSay("%s: command not found.\n", name)
	if ok, err := conjureYes("Make it with lt?"); err != nil || !ok {
		conjureExit(exitNotFound)
		return nil
	}
	saved, err := conjureNew(ctx, name, "")
	if err != nil {
		return err
	}
	if !saved {
		conjureExit(exitNotFound)
		return nil
	}
	if len(args) == 0 {
		return nil
	}
	conjureSay("\n")
	return conjureRun(name, args, false)
}

func conjureFix(ctx context.Context, name, wrong string) error {
	store := conjureStore()
	r, code, err := store.Load(name)
	if err != nil {
		return err
	}
	given, err := conjureGiven("lt conjure fix")
	if err != nil {
		return err
	}
	if wrong == "" {
		if wrong, err = conjureLine("What is wrong with " + name + "? "); err != nil {
			return err
		}
		if wrong == "" {
			return errConjureStopped
		}
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	b := conjure.Builder{Ask: conjureAsk}
	if !r.Needs.Empty() {
		g, err := conjureGranted(r)
		if err != nil {
			return err
		}
		b.Needs = r.Needs
		a, err := conjureLine(fmt.Sprintf("Try it on what it finds now? Your model (%s) sees the first lines of that, and results that have to be corrected. [Y/n] ", conjureHost()))
		if err != nil {
			return err
		}
		if a = strings.ToLower(a); a == "" || a == "y" || a == "yes" {
			if b.Sample, err = conjure.NewLive(ctx, g, conjureKeep()...).Sample(); err != nil {
				return err
			}
		}
	} else if b.Sample, err = conjureSample(given, wrong+"\n"+r.About); err != nil {
		return err
	}
	conjureSay("Planning the change with %s ...\n", cleanLine(cfg.Model))
	plan, err := b.Plan(ctx, name, r.About+"\nThe command exists already. Change it so that: "+wrong+"\nKeep the rest, and use the change in every one of the uses.")
	if err != nil {
		return err
	}
	if plan.Looks {
		return errors.New("lt cannot make this change: the command would have to look around on your computer, and it was made without that. Make a new command for it")
	}
	if plan.Cannot != "" {
		return fmt.Errorf("lt cannot make this change: %s", cleanLine(plan.Cannot))
	}
	if plan.Writes && !r.Writes {
		conjureSay("Until now it only read files. With this change:\n%s", conjureWritesNote)
		if ok, err := conjureYes("Let it write files?"); err != nil || !ok {
			return err
		}
		r.Writes = true
	}
	r.About = strings.TrimSpace(r.About + "\n" + wrong + "\n" + plan.Details)
	r.Usage = conjureUsage(name, plan.Usage)
	// An old example may be what is wrong. Show it with its new result instead
	// of insisting on the old one.
	before := r.Examples
	r.Examples = nil
	uses := slices.Clone(plan.Uses[:min(len(plan.Uses), 3)])
	for _, e := range before {
		if conjureFind(uses, e) < 0 {
			uses = append(uses, e)
		}
	}
	_, err = conjureShape(ctx, b, store, r, uses, before, code, wrong)
	return err
}

// conjureAdd builds a command from a recipe file, or from a recipe in the
// registry by its name.
func conjureAdd(ctx context.Context, arg string) error {
	if isRecipeFile(arg) {
		f, err := os.Open(arg)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		text, err := readCapped(f)
		if err != nil {
			return err
		}
		r, err := conjure.ParseRecipe(text)
		if err != nil {
			return fmt.Errorf("%s: %w", arg, err)
		}
		_, err = conjureAddRecipe(ctx, r)
		return err
	}
	reg, ok := conjureRegistry()
	if !ok {
		return errors.New("the registry is off: set conjure_registry in your config to fetch shared recipes")
	}
	r, err := reg.Recipe(ctx, arg)
	if err != nil {
		return err
	}
	_, err = conjureAddRecipe(ctx, r)
	return err
}

func runConjureList(*cobra.Command, []string) error {
	recipes, err := conjureStore().List()
	if err != nil {
		return err
	}
	if len(recipes) == 0 {
		fmt.Println(`No conjured commands yet. Make one: lt conjure <name> "what it should do"`)
		return nil
	}
	width := 0
	for _, r := range recipes {
		width = max(width, len(r.Name))
	}
	for _, r := range recipes {
		first, _, _ := strings.Cut(r.About, "\n")
		about := []rune(cleanLine(first))
		if r.Writes {
			about = append([]rune("[writes files] "), about...)
		}
		if !r.Needs.Empty() {
			about = append([]rune("[looks around] "), about...)
		}
		if len(about) > 70 {
			about = append(about[:69], '…')
		}
		fmt.Printf("%-*s  %s\n", width, r.Name, string(about))
	}
	return nil
}

func runConjureShow(_ *cobra.Command, args []string) error {
	r, _, err := conjureStore().Load(args[0])
	if err != nil {
		return err
	}
	b, err := r.YAML()
	if err != nil {
		return err
	}
	if err := conjurePrint(string(b)); err != nil {
		return err
	}
	if g, ok := conjureStore().Grant(r); ok && !r.Needs.Empty() && conjureShown() {
		conjureSay("\nYou allowed this. %sChange it with: lt conjure allow %s\n", conjureAllowText(r.Name, g), r.Name)
	}
	return nil
}

func runConjureRemove(_ *cobra.Command, args []string) error {
	if err := conjureStore().Remove(args[0]); err != nil {
		return err
	}
	if err := conjureUnlink(args[0]); err != nil {
		return err
	}
	fmt.Println("Removed " + args[0] + ".")
	return nil
}
