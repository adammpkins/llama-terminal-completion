package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/roles"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/tune"
)

// Flags of roleTuneCmd, package level so tests can set and reset them.
var (
	tuneDays int
	tuneYes  bool
	tuneUndo bool
)

// nowFunc is the clock tune uses for --days; tests pin it.
var nowFunc = time.Now

// isTerminalFunc reports whether r is an interactive terminal; tests replace
// it.
var isTerminalFunc = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

var roleTuneCmd = &cobra.Command{
	Use:   "tune [role]",
	Short: "Learn from the audit log and update a role's system prompt",
	Long: `Scan the agent audit log for recurring failures and propose the lessons
as additions to a role's system prompt. The proposal is shown as a unified
diff and saved only after confirmation; --yes saves without asking, and a
run without a terminal and without --yes changes nothing.

The role is taken from the argument, else --role, else the config default.
Tuning a built-in role saves a user copy. --undo removes the learned section
again.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runTune,
}

// runTune implements "lt role tune".
func runTune(cmd *cobra.Command, args []string) error {
	name := ""
	switch {
	case len(args) == 1:
		name = args[0]
	case roleName != "":
		name = roleName
	default:
		name = cfg.DefaultRole
	}
	if name == "" {
		return fmt.Errorf("no role to tune: pass a role name, select one with --role, or set a default role in the config; create a role with lt role add <name>")
	}
	r, err := roles.Load(name)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if tuneUndo {
		return undoLearned(cmd, r, out)
	}

	data, err := os.ReadFile(auditLogPath())
	if err != nil {
		if os.IsNotExist(err) {
			_, _ = fmt.Fprintf(out, "no audit log at %s yet; run the agent a few times first\n", auditLogPath())
			return nil
		}
		return err
	}
	var since time.Time
	if tuneDays > 0 {
		since = nowFunc().Add(-time.Duration(tuneDays) * 24 * time.Hour)
	}
	findings, err := tune.Analyze(bytes.NewReader(data), since)
	if err != nil {
		return err
	}
	if len(findings) == 0 {
		if tuneDays > 0 {
			_, _ = fmt.Fprintf(out, "no findings in the last %d days\n", tuneDays)
		} else {
			_, _ = fmt.Fprintln(out, "no findings in the audit log")
		}
		return nil
	}
	for _, f := range findings {
		_, _ = fmt.Fprintf(out, "%dx %s: %s\n", f.Count, f.ID, f.Example)
	}
	proposed, _ := tune.Propose(r.System, findings)
	if proposed == r.System {
		_, _ = fmt.Fprintf(out, "role %q already contains these learnings; nothing to change\n", name)
		return nil
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprint(out, hunks.Unified(name, hunks.Diff(r.System, proposed, 3)))
	return saveChange(cmd, r, proposed, out)
}

// undoLearned removes the learned section of a role's system prompt.
func undoLearned(cmd *cobra.Command, r *roles.Role, out io.Writer) error {
	proposed, _ := tune.Propose(r.System, nil)
	if proposed == r.System {
		_, _ = fmt.Fprintf(out, "role %q has no learned section to remove\n", r.Name)
		return nil
	}
	_, _ = fmt.Fprint(out, hunks.Unified(r.Name, hunks.Diff(r.System, proposed, 3)))
	return saveChange(cmd, r, proposed, out)
}

// saveChange confirms the proposed system prompt (unless --yes) and saves the
// role, reporting what happened to out.
func saveChange(cmd *cobra.Command, r *roles.Role, proposed string, out io.Writer) error {
	if !tuneYes {
		if !isTerminalFunc(cmd.InOrStdin()) {
			_, _ = fmt.Fprintln(out, "not a terminal; nothing saved (use --yes to save without asking)")
			return nil
		}
		ok, err := shellrun.Confirm(fmt.Sprintf("Save this change to role %q? [y/N] ", r.Name), cmd.InOrStdin(), out)
		if err != nil {
			return err
		}
		if !ok {
			_, _ = fmt.Fprintln(out, "not saved")
			return nil
		}
	}
	builtin := isBuiltinRole(r.Name)
	r.System = proposed
	if err := roles.Save(r); err != nil {
		return err
	}
	if builtin {
		_, _ = fmt.Fprintf(out, "%s is a built-in role; saved a user copy at %s\n", r.Name, filepath.Join(roles.RolesDir(), r.Name+".yaml"))
	} else {
		_, _ = fmt.Fprintf(out, "saved role %q\n", r.Name)
	}
	return nil
}

// isBuiltinRole reports whether name is a compiled-in role that has no user
// file yet, so saving it creates a user copy.
func isBuiltinRole(name string) bool {
	_, err := os.Stat(filepath.Join(roles.RolesDir(), name+".yaml"))
	return os.IsNotExist(err)
}

func init() {
	roleTuneCmd.Flags().IntVar(&tuneDays, "days", 30, "how many days of the audit log to scan (0 = all)")
	roleTuneCmd.Flags().BoolVar(&tuneYes, "yes", false, "save without asking")
	roleTuneCmd.Flags().BoolVar(&tuneUndo, "undo", false, "remove the learned section instead of proposing additions")
	roleCmd.AddCommand(roleTuneCmd)
}
