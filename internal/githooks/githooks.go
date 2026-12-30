// Package githooks installs, removes and lists lt's block in a
// repository's git hooks without harming what is already there.
//
// The block sits between "# >>> lt >>>" and "# <<< lt <<<" in a POSIX sh
// hook script. It runs nothing when lt is not on PATH or when LT_HOOK is
// already set (lt itself is committing), sets LT_HOOK=1 for the command,
// and stops the hook with the command's exit code only for blocking hooks.
package githooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// blockStart and blockEnd delimit lt's block inside a hook script.
	blockStart = "# >>> lt >>>"
	blockEnd   = "# <<< lt <<<"

	// hookMode is the permission of every hook file this package writes.
	hookMode = 0o755
)

// managedHooks are the hooks lt can install, in the order List returns them.
var managedHooks = []string{"pre-commit", "post-commit", "pre-push"}

// Action is one lt entry inside a git hook.
type Action struct {
	// Hook is "pre-commit", "post-commit" or "pre-push".
	Hook string
	// Command is the shell command line lt runs, stored and shown as given.
	Command string
	// Blocking reports whether a non-zero exit stops the hook with that
	// code. Only pre-commit and pre-push may block: git ignores the exit
	// status of post-commit.
	Blocking bool
}

// gitEnv is the environment git children run with: the process environment
// minus GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE and GIT_COMMON_DIR, so a
// lookup resolves the repository at the given directory alone.
func gitEnv() []string {
	ignore := map[string]bool{
		"GIT_DIR":        true,
		"GIT_WORK_TREE":  true,
		"GIT_INDEX_FILE": true,
		"GIT_COMMON_DIR": true,
	}
	env := os.Environ()
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if !ignore[name] {
			kept = append(kept, kv)
		}
	}
	return kept
}

// gitRun runs git in dir and returns its stdout. Tests replace it to avoid
// needing a git installation.
var gitRun = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	return cmd.Output()
}

// HooksDir returns the directory holding the repository's git hooks as
// resolved by git itself, so core.hooksPath and worktrees are honoured. The
// result depends only on repo: GIT_DIR and friends inherited from the
// environment are ignored. The returned path is absolute.
func HooksDir(ctx context.Context, repo string) (string, error) {
	out, err := gitRun(ctx, repo, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", fmt.Errorf("find hooks dir in %s: %w", repo, err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", fmt.Errorf("find hooks dir in %s: git returned an empty path", repo)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(repo, p)
	}
	return p, nil
}

// Install writes a's block into the hook file dir/a.Hook, creating the file
// with a "#!/bin/sh" shebang when it does not exist. An existing hook must
// start with a shell shebang (sh, bash or similar); every byte outside the
// block is kept, and the block sits right after the shebang line so an
// "exit" further down cannot skip it. Installing a hook that already has a
// block replaces the block. The file is written atomically with mode 0o755;
// a hook that is not a shell script is left untouched and reported as an
// error.
func Install(dir string, a Action) error {
	if err := checkAction(a); err != nil {
		return err
	}
	path := filepath.Join(dir, a.Hook)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Git does not promise that the hooks folder exists.
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create hooks folder: %w", err)
		}
		return writeAtomic(path, []byte("#!/bin/sh\n"+renderBlock(a)))
	case err != nil:
		return fmt.Errorf("read hook %s: %w", path, err)
	}
	updated, err := updateHook(string(data), a)
	if err != nil {
		return err
	}
	return writeAtomic(path, []byte(updated))
}

// Remove deletes the lt block from the hook file dir/hook and reports
// whether it found one. When nothing but the shebang and white space is
// left, the file is deleted; otherwise the remainder is written back
// atomically with mode 0o755. A missing file or a file without a block
// reports removed=false and a nil error.
func Remove(dir, hook string) (bool, error) {
	if !isManagedHook(hook) {
		return false, fmt.Errorf("unknown hook %q: want pre-commit, post-commit or pre-push", hook)
	}
	path := filepath.Join(dir, hook)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read hook %s: %w", path, err)
	}
	rest, ok := stripBlock(string(data))
	if !ok {
		return false, nil
	}
	if onlyShebangAndSpace(rest) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("delete hook %s: %w", path, err)
		}
		return true, nil
	}
	if err := writeAtomic(path, []byte(rest)); err != nil {
		return false, err
	}
	return true, nil
}

// List reads the lt blocks from dir and returns one Action per hook that
// carries one, in the order pre-commit, post-commit, pre-push. Hooks that
// are missing or carry no block are skipped.
func List(dir string) ([]Action, error) {
	var out []Action
	for _, hook := range managedHooks {
		data, err := os.ReadFile(filepath.Join(dir, hook))
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return nil, fmt.Errorf("read hook %s: %w", hook, err)
		}
		a, ok := parseBlock(string(data), hook)
		if !ok {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// checkAction validates a before anything is written.
func checkAction(a Action) error {
	if !isManagedHook(a.Hook) {
		return fmt.Errorf("unknown hook %q: want pre-commit, post-commit or pre-push", a.Hook)
	}
	if a.Command == "" {
		return errors.New("command must not be empty")
	}
	if strings.ContainsAny(a.Command, "\n\r\x00") {
		return errors.New("command must stay on one line and must not contain NUL bytes")
	}
	if strings.Contains(a.Command, blockStart) || strings.Contains(a.Command, blockEnd) {
		return errors.New("command must not contain the lt block markers")
	}
	if a.Blocking && a.Hook == "post-commit" {
		return errors.New("post-commit cannot block: git ignores its exit status")
	}
	return nil
}

func isManagedHook(hook string) bool {
	for _, h := range managedHooks {
		if hook == h {
			return true
		}
	}
	return false
}

// updateHook rewrites an existing hook file: it keeps every byte outside
// the old block and puts the new block right after the shebang line.
func updateHook(s string, a Action) (string, error) {
	head, rest := splitFirstLine(s)
	shebang := strings.TrimSuffix(head, "\n")
	shebang = strings.TrimSuffix(shebang, "\r")
	if !strings.HasPrefix(shebang, "#!") {
		return "", fmt.Errorf("hook %s: no shebang line, not a shell script", a.Hook)
	}
	if !shellShebang(shebang) {
		return "", fmt.Errorf("hook %s: shebang %s is not a shell", a.Hook, shebang)
	}
	rest, _ = stripBlock(rest)
	if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	return head + renderBlock(a) + rest, nil
}

// shellShebang reports whether a shebang line names a shell interpreter,
// directly or through env.
func shellShebang(line string) bool {
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(fields) == 0 {
		return false
	}
	prog := fields[0]
	if filepath.Base(prog) == "env" {
		for _, f := range fields[1:] {
			if !strings.HasPrefix(f, "-") {
				prog = f
				break
			}
		}
	}
	switch filepath.Base(prog) {
	case "sh", "bash", "dash", "zsh", "ksh", "ash":
		return true
	}
	return false
}

// renderBlock builds the lt block for a. Line endings are \n.
func renderBlock(a Action) string {
	blocking := "no"
	if a.Blocking {
		blocking = "yes"
	}
	stdin := ""
	if a.Hook == "pre-push" {
		// Git feeds pre-push the pushed refs on stdin; keep that data for
		// whatever follows the block.
		stdin = " </dev/null"
	}
	run := "    LT_HOOK=1 " + a.Command + stdin
	var b strings.Builder
	b.WriteString(blockStart + "\n")
	fmt.Fprintf(&b, "# lt-hook: %s\n", a.Hook)
	fmt.Fprintf(&b, "# lt-command: %s\n", a.Command)
	fmt.Fprintf(&b, "# lt-blocking: %s\n", blocking)
	b.WriteString("if command -v lt >/dev/null 2>&1 && [ -z \"${LT_HOOK:-}\" ]; then\n")
	if a.Blocking {
		b.WriteString(run + "\n")
		b.WriteString("    status=$?\n")
		b.WriteString("    if [ \"$status\" -ne 0 ]; then\n")
		b.WriteString("        exit \"$status\"\n")
		b.WriteString("    fi\n")
		b.WriteString("elif [ -z \"${LT_HOOK:-}\" ]; then\n")
		fmt.Fprintf(&b, "    echo \"lt is not on the PATH: the %s check did not run\" >&2\n", a.Hook)
	} else {
		b.WriteString(run + " || :\n")
	}
	b.WriteString("fi\n")
	b.WriteString(blockEnd + "\n")
	return b.String()
}

// splitFirstLine splits s into its first line (newline included when
// present) and the remainder.
func splitFirstLine(s string) (head, rest string) {
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		return s, ""
	}
	return s[:i+1], s[i+1:]
}

// blockLines returns the line indices of the block's start and end markers.
func blockLines(s string) (start, end int, ok bool) {
	lines := strings.Split(s, "\n")
	start = -1
	for i, l := range lines {
		t := strings.TrimSuffix(l, "\r")
		switch {
		case t == blockStart && start == -1:
			start = i
		case t == blockEnd && start != -1:
			return start, i, true
		}
	}
	return 0, 0, false
}

// stripBlock removes every lt block from s, wherever each sits, and reports
// whether any was present.
func stripBlock(s string) (string, bool) {
	changed := false
	for {
		one, ok := stripOneBlock(s)
		if !ok {
			return s, changed
		}
		s, changed = one, true
	}
}

func stripOneBlock(s string) (string, bool) {
	start, end, ok := blockLines(s)
	if !ok {
		return s, false
	}
	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines)-(end-start+1))
	kept = append(kept, lines[:start]...)
	kept = append(kept, lines[end+1:]...)
	return strings.Join(kept, "\n"), true
}

// parseBlock reads the lt block out of a hook file. The hook name comes
// from the file, not from the block.
func parseBlock(s, hook string) (Action, bool) {
	start, end, ok := blockLines(s)
	if !ok {
		return Action{}, false
	}
	lines := strings.Split(s, "\n")
	a := Action{Hook: hook}
	foundCmd := false
	for _, l := range lines[start+1 : end] {
		l = strings.TrimSuffix(l, "\r")
		switch {
		case strings.HasPrefix(l, "# lt-command: "):
			a.Command = l[len("# lt-command: "):]
			foundCmd = true
		case strings.HasPrefix(l, "# lt-blocking: "):
			a.Blocking = l[len("# lt-blocking: "):] == "yes"
		}
	}
	if !foundCmd {
		return Action{}, false
	}
	return a, true
}

// onlyShebangAndSpace reports whether s holds at most one shebang line plus
// white space.
func onlyShebangAndSpace(s string) bool {
	head, rest := splitFirstLine(s)
	line := strings.TrimSuffix(head, "\r")
	if strings.HasPrefix(line, "#!") {
		s = rest
	}
	return strings.TrimSpace(s) == ""
}

// writeAtomic writes data to path atomically: a temporary file in the same
// directory is filled, set to hookMode and renamed over path.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }() // no-op once the rename has succeeded
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write hook %s: %w", path, err)
	}
	if err := tmp.Chmod(hookMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set mode on hook %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close hook %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("rename hook %s: %w", path, err)
	}
	return nil
}
