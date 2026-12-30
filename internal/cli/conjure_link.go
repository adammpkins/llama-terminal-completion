package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/spf13/cobra"
)

// Launchers are programs named like the conjured commands, for the places that
// have no shell hook: cmd.exe, scripts, editors, make. On Windows a launcher is
// lt itself under another name (a hard link), which looks at its own name. A
// .cmd file would not do: cmd.exe reads the arguments once more, so that one
// with & or | in it could run another program.

// exitHandOver tells the shell hook to call the handler that was there before.
const exitHandOver = 125

// conjureExecutable is package-level so tests can replace it.
var conjureExecutable = os.Executable

func init() {
	conjureCmd.AddCommand(&cobra.Command{
		Use:   "link [name...]",
		Short: "Make conjured commands work in cmd.exe, scripts and editors",
		Long: `Put a launcher for each conjured command, or for the ones you name, in one
folder. Add that folder to your PATH once, and the commands work wherever
programs do. Commands made later get theirs by themselves. Run it again after
you install a newer lt.`,
		RunE: func(_ *cobra.Command, args []string) error { return conjureLink(args) },
	})
}

func conjureBin() string { return filepath.Join(filepath.Dir(getConversationsDir()), "bin") }

func launcherPath(name string) string {
	if getOS() == "windows" {
		name += ".exe"
	}
	return filepath.Join(conjureBin(), name)
}

func conjureLink(names []string) error {
	store := conjureStore()
	if len(names) == 0 {
		recipes, err := store.List()
		if err != nil {
			return err
		}
		for _, r := range recipes {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		return errors.New(`no conjured commands yet; make one: lt conjure <name> "what it should do"`)
	}
	exe, err := conjureExecutable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(conjureBin(), 0o700); err != nil {
		return err
	}
	for _, name := range names {
		if !store.Has(name) {
			return fmt.Errorf("there is no conjured command %s", cleanLine(name))
		}
		if err := writeLauncher(exe, name); err != nil {
			return fmt.Errorf("launcher for %s: %w", name, err)
		}
	}
	dir := conjureBin()
	fmt.Printf("Launchers for %s are in %s\n", strings.Join(names, ", "), dir)
	if !slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) {
		fmt.Println("Add that folder to your PATH to use them by name.")
	}
	return nil
}

func writeLauncher(exe, name string) error {
	path := launcherPath(name)
	if err := conjureUnlink(name); err != nil {
		return err
	}
	if getOS() != "windows" {
		// A link to lt, such as Homebrew's, stays right when lt is updated.
		if found, err := exec.LookPath("lt"); err == nil && filepath.IsAbs(found) && sameFile(found, exe) {
			exe = found
		}
		script := "#!/bin/sh\nexec " + shString(exe) + " conjure run " + name + ` "$@"` + "\n"
		return os.WriteFile(path, []byte(script), 0o700) //nolint:gosec // it is a program
	}
	if os.Link(exe, path) == nil {
		return nil
	}
	// Another disk, or one without hard links: a copy does it too.
	from, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	return errors.Join(err, to.Close())
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// conjureRelink gives a new command its launcher, if the user uses launchers.
func conjureRelink(name string) {
	if _, err := os.Stat(conjureBin()); err != nil {
		return
	}
	exe, err := conjureExecutable()
	if err == nil {
		err = writeLauncher(exe, name)
	}
	if err != nil {
		conjureSay("Could not make its launcher: %s\n", cleanLine(err.Error()))
	}
}

// conjureUnlink deletes the launcher of a command, if it has one.
func conjureUnlink(name string) error {
	if err := conjure.ValidName(name); err != nil {
		return err
	}
	err := os.Remove(launcherPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// conjureLaunched reports whether this program was started as a launcher, and
// with which arguments lt then runs.
func conjureLaunched() ([]string, bool) {
	exe, err := conjureExecutable()
	if err != nil {
		return nil, false
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	if name == "lt" || conjure.ValidName(name) != nil || !sameFile(filepath.Dir(exe), conjureBin()) {
		return nil, false
	}
	return append([]string{"conjure", "run", name}, os.Args[1:]...), true
}

// conjureHookArgs returns the arguments of a missing command. The PowerShell
// hook hands them over in the environment, each one ended by a zero byte,
// because PowerShell changes some of them on the way to a program.
func conjureHookArgs(args []string) ([]string, error) {
	packed := os.Getenv("LT_CONJURE_ARGS")
	if packed == "" {
		return args, nil
	}
	_ = os.Unsetenv("LT_CONJURE_ARGS")
	b, err := base64.StdEncoding.DecodeString(packed)
	if err != nil {
		return nil, fmt.Errorf("LT_CONJURE_ARGS: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
}

// conjureText8 makes piped text look like the examples: Windows programs, and
// PowerShell, end lines with a carriage return and may start with a byte order
// mark.
func conjureText8(s string) string {
	s = strings.TrimPrefix(s, "\ufeff")
	if getOS() == "windows" {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	return s
}
