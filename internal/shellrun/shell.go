package shellrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// ResolveShell picks the shell to use: the configured one, else $SHELL, else
// the best one this system has. A configured shell that does not exist is
// passed over, because older versions wrote /bin/zsh into every config file.
func ResolveShell(configured string) string {
	for _, s := range []string{configured, os.Getenv("SHELL")} {
		if s == "" {
			continue
		}
		if path, err := exec.LookPath(s); err == nil {
			return path
		}
	}
	if runtime.GOOS != "windows" {
		return "/bin/sh"
	}
	// Models write POSIX commands far more reliably than PowerShell, so Git's
	// bash comes first. A bare "bash" on Windows can be WSL, which sees other
	// files and other programs, so it is never looked up by name.
	if path := gitBash(); path != "" {
		return path
	}
	for _, s := range []string{"pwsh", "powershell"} {
		if path, err := exec.LookPath(s); err == nil {
			return path
		}
	}
	return "cmd"
}

// gitBash finds the bash of Git for Windows, or returns "".
func gitBash() string {
	var roots []string
	if git, err := exec.LookPath("git"); err == nil {
		// <root>\cmd\git.exe, <root>\bin\git.exe or <root>\mingw64\bin\git.exe
		up := filepath.Dir(filepath.Dir(git))
		roots = append(roots, up, filepath.Dir(up))
	}
	for _, env := range []string{"ProgramFiles", "LocalAppData"} {
		if dir := os.Getenv(env); dir != "" {
			roots = append(roots, filepath.Join(dir, "Git"), filepath.Join(dir, "Programs", "Git"))
		}
	}
	for _, root := range roots {
		path := filepath.Join(root, "bin", "bash.exe")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// shellName is the program's name without folder and extension: "bash".
func shellName(path string) string {
	// Not filepath.Base: a Windows path must also be read right elsewhere.
	base := strings.ToLower(path[strings.LastIndexAny(path, `/\`)+1:])
	return strings.TrimSuffix(base, ".exe")
}

// Describe says in a few words which shell commands run in, for prompts and
// tool descriptions: the model must know which syntax to write.
func Describe(configured string) string {
	system := map[string]string{"windows": "Windows", "darwin": "macOS", "linux": "Linux"}[runtime.GOOS]
	if system == "" {
		system = runtime.GOOS
	}
	name := shellName(ResolveShell(configured))
	switch name {
	case "pwsh", "powershell":
		return "PowerShell on " + system + " (PowerShell syntax, not POSIX)"
	case "cmd":
		return "cmd.exe on " + system + " (batch syntax, not POSIX)"
	case "bash":
		if runtime.GOOS == "windows" {
			return "Git Bash on Windows (POSIX syntax; double the slash of Windows switches: cmd //c, taskkill //PID)"
		}
	}
	return name + " on " + system
}

var cmdSlash = regexp.MustCompile(`(?i)\bcmd(\.exe)?\s+/[ck]\b`)

// SlashNote explains why "cmd /c" did nothing in Git Bash, which takes the
// switch for a path, so that cmd starts without a command. It is empty when
// command has no such call.
func SlashNote(command, configured string) string {
	if runtime.GOOS != "windows" || !cmdSlash.MatchString(command) || shellName(ResolveShell(configured)) != "bash" {
		return ""
	}
	return "[Git Bash turned /c into a path, so cmd did not run the command. Write cmd //c, or use the POSIX command.]"
}

// shellArgs returns the arguments that make the shell run one command.
func shellArgs(path, command string) []string {
	switch shellName(path) {
	case "pwsh", "powershell":
		return []string{"-NoProfile", "-Command", command}
	case "cmd":
		return []string{"/C", command}
	}
	return []string{"-c", command}
}

// shellCommand builds the process for one command.
func shellCommand(ctx context.Context, command, shell string) *exec.Cmd {
	path := ResolveShell(shell)
	cmd := exec.CommandContext(ctx, path, shellArgs(path, command)...)
	// A child that got away can hold the output pipe open; do not wait for
	// that forever.
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
