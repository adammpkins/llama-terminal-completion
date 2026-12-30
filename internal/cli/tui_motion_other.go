//go:build !windows

package cli

import (
	"os"
	"runtime"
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
