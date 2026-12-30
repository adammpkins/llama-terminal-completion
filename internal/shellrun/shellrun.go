// Package shellrun centralizes shell command execution, dangerous-command
// detection, and confirmation prompting. It is shared by the `cmd` CLI command
// and the agent's run_command tool so the danger heuristics live in one place
// and there is no import cycle between the cli and tools packages.
package shellrun

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// dangerousPatterns are regexes matched against a candidate command. Kept as a
// package var (compiled once) and intentionally conservative — false negatives
// are backstopped by the confirmation prompt.
var dangerousPatterns = []*regexp.Regexp{
	regexp.MustCompile(`>\s*/dev/sd`),
	regexp.MustCompile(`mkfs\.`),
	regexp.MustCompile(`dd\s+if=`),
	regexp.MustCompile(`:\(\)\{`),              // fork bomb
	regexp.MustCompile(`chmod\s+-R\s+777\s+/`), // recursive chmod on root
	// Download and run: any common shell, also through sudo or with a path.
	regexp.MustCompile(`\b(curl|wget)\b.*\|\s*(sudo\s+(-\S+\s+)*)?(\S*/)?(ba|z|da|k|fi)?sh\b`),
	// Windows: wiping a drive or folder tree, formatting, download-and-run.
	regexp.MustCompile(`(?i)remove-item\b.*-recurse.*\b[a-z]:[\\/]?(\s|"|'|\*|$)`),
	regexp.MustCompile(`(?i)\b(rd|rmdir|del|erase)\s+(.*\s)?/s\b`),
	regexp.MustCompile(`(?i)\bformat(\.com)?\s+[a-z]:`),
	regexp.MustCompile(`(?i)\b(iwr|irm|invoke-webrequest|invoke-restmethod)\b.*\|\s*(iex|invoke-expression)`),
}

// rmTarget finds an rm with options and a target that starts at the root or is
// a bare *. The first group holds the options.
var rmTarget = regexp.MustCompile(`\brm\s+((?:-\S+\s+)+)["']?[/*]`)

// removesTree reports whether command has an rm that is recursive and forced,
// in any spelling: -rf, -fr, -r -f, --recursive --force.
func removesTree(command string) bool {
	for _, m := range rmTarget.FindAllStringSubmatch(command, -1) {
		recursive, force := false, false
		for _, opt := range strings.Fields(m[1]) {
			short := !strings.HasPrefix(opt, "--")
			recursive = recursive || opt == "--recursive" || short && strings.ContainsAny(opt, "rR")
			force = force || opt == "--force" || short && strings.Contains(opt, "f")
		}
		if recursive && force {
			return true
		}
	}
	return false
}

// IsDangerous reports whether a command matches a known dangerous pattern.
func IsDangerous(command string) bool {
	for _, p := range dangerousPatterns {
		if p.MatchString(command) {
			return true
		}
	}
	return removesTree(command)
}

// RunInteractive runs command through shell with the process's standard
// streams wired to os.Stdin/Stdout/Stderr — for foreground, interactive use.
func RunInteractive(command, shell string) error {
	cmd := shellCommand(context.Background(), command, shell)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("command exited with code %d", exitErr.ExitCode())
		}
		return fmt.Errorf("failed to run command: %w", err)
	}
	return nil
}

// RunCapture runs command through shell and returns its combined
// stdout+stderr — for programmatic/agent use where the output is fed back to
// the model. A non-zero exit is returned as an error with the captured output
// included so callers can surface it.
func RunCapture(ctx context.Context, command, shell string) (string, error) {
	return RunCaptureIn(ctx, "", command, shell)
}

// RunCaptureIn is RunCapture in the folder dir; "" is the current one.
func RunCaptureIn(ctx context.Context, dir, command, shell string) (string, error) {
	cmd := shellCommand(ctx, command, shell)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := runTree(cmd)
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return out.String(), fmt.Errorf("command exited with code %d", exitErr.ExitCode())
		}
		return out.String(), fmt.Errorf("failed to run command: %w", err)
	}
	return out.String(), nil
}

// runTree runs cmd. When its context ends, everything it started ends too.
func runTree(cmd *exec.Cmd) error {
	var kill func() error
	ready := make(chan struct{})
	cmd.Cancel = func() error {
		<-ready
		return kill()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	kill, release := processTree(cmd.Process)
	defer release()
	close(ready)
	return cmd.Wait()
}

// Confirm writes prompt to out and reads a yes/no answer from in. It returns
// true only for "y"/"yes" (case-insensitive). A nil reader defaults to stdin.
func Confirm(prompt string, in io.Reader, out io.Writer) (bool, error) {
	if in == nil {
		in = os.Stdin
	}
	_, _ = fmt.Fprint(out, prompt)
	reader := bufio.NewReader(in)
	response, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return false, err
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes", nil
}
