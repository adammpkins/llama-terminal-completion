package cli

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestGetClipboardCommandDarwin(t *testing.T) {
	// Save and restore original
	origGetOS := getOS
	defer func() { getOS = origGetOS }()

	getOS = func() string { return "darwin" }

	cmd, err := getClipboardCommand(t.Context())
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cmd == nil {
		t.Fatal("Expected command, got nil")
	}
	if cmd.Path == "" && cmd.Args[0] != "pbcopy" {
		t.Errorf("Expected pbcopy command")
	}
}

func TestGetClipboardCommandLinux(t *testing.T) {
	origGetOS := getOS
	origLookPath := lookPath
	defer func() {
		getOS = origGetOS
		lookPath = origLookPath
	}()

	getOS = func() string { return "linux" }
	for _, tt := range []struct {
		name    string
		display string
		tools   []string
		want    []string
	}{
		{"Wayland with only wl-copy", "wayland-0", []string{"wl-copy"}, []string{"wl-copy", "--type", "text/plain"}},
		{"Wayland prefers wl-copy", "wayland-0", []string{"wl-copy", "xclip", "xsel"}, []string{"wl-copy", "--type", "text/plain"}},
		{"Wayland without wl-copy", "wayland-0", []string{"xclip", "xsel"}, []string{"xclip", "-selection", "clipboard"}},
		{"X11 prefers xclip", "", []string{"wl-copy", "xclip", "xsel"}, []string{"xclip", "-selection", "clipboard"}},
		{"X11 with only xsel", "", []string{"xsel"}, []string{"xsel", "--clipboard", "--input"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("WAYLAND_DISPLAY", tt.display)
			lookPath = func(file string) (string, error) {
				for _, tool := range tt.tools {
					if file == tool {
						return "/usr/bin/" + file, nil
					}
				}
				return "", fmt.Errorf("not found")
			}

			cmd, err := getClipboardCommand(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(cmd.Args) != len(tt.want) {
				t.Fatalf("got %q, want %q", cmd.Args, tt.want)
			}
			for i, want := range tt.want {
				if cmd.Args[i] != want {
					t.Errorf("argument %d: got %q, want %q", i, cmd.Args[i], want)
				}
			}
		})
	}
}

func TestGetClipboardCommandLinuxNoTool(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	origGetOS := getOS
	origLookPath := lookPath
	defer func() {
		getOS = origGetOS
		lookPath = origLookPath
	}()

	getOS = func() string { return "linux" }
	lookPath = func(file string) (string, error) {
		return "", fmt.Errorf("not found")
	}

	_, err := getClipboardCommand(t.Context())
	if err == nil {
		t.Fatal("Expected error when no clipboard tool found")
	}
	if err.Error() != "no clipboard tool found (install wl-clipboard, xclip or xsel)" {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestGetClipboardCommandWindows(t *testing.T) {
	origGetOS := getOS
	defer func() { getOS = origGetOS }()

	getOS = func() string { return "windows" }

	cmd, err := getClipboardCommand(t.Context())
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cmd == nil {
		t.Fatal("Expected command, got nil")
	}
}

func TestGetClipboardCommandUnsupported(t *testing.T) {
	origGetOS := getOS
	defer func() { getOS = origGetOS }()

	getOS = func() string { return "freebsd" }

	_, err := getClipboardCommand(t.Context())
	if err == nil {
		t.Fatal("Expected error for unsupported platform")
	}
	if err.Error() != "unsupported platform: freebsd" {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestCopyToClipboardWithMock(t *testing.T) {
	origRunCmd := runClipboardCmd
	origGetOS := getOS
	defer func() {
		runClipboardCmd = origRunCmd
		getOS = origGetOS
	}()

	getOS = func() string { return "darwin" }
	runClipboardCmd = func(cmd *exec.Cmd) error {
		return nil // Success
	}

	err := copyToClipboard("test content")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
}

func TestCopyToClipboardError(t *testing.T) {
	origRunCmd := runClipboardCmd
	origGetOS := getOS
	defer func() {
		runClipboardCmd = origRunCmd
		getOS = origGetOS
	}()

	getOS = func() string { return "darwin" }
	runClipboardCmd = func(cmd *exec.Cmd) error {
		return fmt.Errorf("clipboard failed")
	}

	err := copyToClipboard("test content")
	if err == nil {
		t.Fatal("Expected error")
	}
	if err.Error() != "clipboard failed" {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestCopyToClipboardUnsupportedOS(t *testing.T) {
	origGetOS := getOS
	defer func() { getOS = origGetOS }()

	getOS = func() string { return "plan9" }

	err := copyToClipboard("test")
	if err == nil {
		t.Fatal("Expected error for unsupported platform")
	}
}

// Only on GitHub's own Windows machine: anywhere else it would replace what the
// developer has copied.
func TestClipboardKeepsUmlautsOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("changes the real clipboard")
	}
	old := runClipboardCmd
	t.Cleanup(func() { runClipboardCmd = old })
	runClipboardCmd = func(cmd *exec.Cmd) error { return cmd.Run() }
	const text = "Grüße – 日本 🦙 \"q\"\nzwei"
	if err := copyToClipboard(text); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes((Get-Clipboard -Raw)))").Output()
	if err != nil {
		t.Fatal(err)
	}
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil || string(got) != text {
		t.Errorf("got %q, %v", got, err)
	}
}
