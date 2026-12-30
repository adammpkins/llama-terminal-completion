//go:build !windows

package cli

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// systemReducedMotion reports whether the desktop asks for reduced motion:
// "Reduce motion" on macOS, animations switched off in GNOME. Over SSH the
// desktop of the far machine is not the user's, so nothing is asked.
func systemReducedMotion() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if runtime.GOOS == "darwin" {
		return commandSays("1", "defaults", "read", "com.apple.universalaccess", "reduceMotion")
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	return commandSays("false", "gsettings", "get", "org.gnome.desktop.interface", "enable-animations")
}

// commandSays runs a short system command and reports whether its output,
// trimmed, is want. A command that is missing or slow says no.
func commandSays(want string, name string, args ...string) bool {
	path, err := exec.LookPath(name)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).Output()
	return err == nil && strings.Trim(strings.TrimSpace(string(out)), "'\"") == want
}
