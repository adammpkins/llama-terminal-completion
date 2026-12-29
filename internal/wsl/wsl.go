// Package wsl detects whether a Windows host has a usable WSL2 default
// distro with Ollama inside it, and renders a one-time hint that
// suggests running lt from inside WSL2 so agent commands stay away from
// Windows files.
package wsl

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// State describes the local WSL situation as seen by Detect.
type State struct {
	// Installed reports whether a WSL2 default distro exists.
	Installed bool
	// Distro is the default WSL2 distro name, or "" when there is none.
	Distro string
	// Inside reports whether lt itself runs inside a WSL distro.
	Inside bool
	// Ollama is "", "running", or "installed": whether an Ollama server
	// answers, or only the binary exists, in Distro.
	Ollama string
}

// runLimit bounds one wsl.exe invocation.
const runLimit = 5 * time.Second

// runFunc executes a program and returns its combined output. Tests
// replace it with a recorder.
var runFunc = runCommand

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, runLimit)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// goosFunc and readProcVersionFunc are seams for tests.
var (
	goosFunc            = func() string { return runtime.GOOS }
	readProcVersionFunc = func() (string, error) {
		b, err := os.ReadFile("/proc/version")
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
)

// Detect inspects the host: whether lt runs inside WSL, whether a WSL2
// default distro exists on Windows, and whether Ollama is reachable
// inside it. Every wsl.exe call is bounded by runLimit.
func Detect(ctx context.Context) State {
	s := State{Inside: inside()}
	if goosFunc() != "windows" {
		return s
	}
	out, err := runFunc(ctx, "wsl.exe", "--list", "--verbose")
	if err != nil {
		return s
	}
	distro, version := ParseList(out)
	s.Distro = distro
	s.Installed = version == 2
	if s.Installed {
		s.Ollama = ollamaStatus(ctx, s.Distro)
	}
	return s
}

func inside() bool {
	if goosFunc() != "linux" {
		return false
	}
	v, err := readProcVersionFunc()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(v), "microsoft")
}

// ollamaStatus probes Distro: a JSON answer from the Ollama API means
// the server runs, a bare path means only the binary is installed.
func ollamaStatus(ctx context.Context, distro string) string {
	script := "curl -s -m 2 http://localhost:11434/api/version || command -v ollama"
	out, err := runFunc(ctx, "wsl.exe", "-d", distro, "--", "sh", "-c", script)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return ""
	}
	if json.Valid([]byte(s)) {
		return "running"
	}
	return "installed"
}

// ParseList parses the output of `wsl --list --verbose`, whatever its
// encoding: UTF-16LE with or without BOM, or UTF-8 (optionally with
// BOM). It returns the default distro (the line marked with "*") and
// its WSL version. docker-desktop and docker-desktop-data are never
// returned as the default; when there is no usable default distro the
// result is ("", 0).
func ParseList(out []byte) (string, int) {
	for _, line := range strings.Split(decode(out), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line[1:])
		if len(fields) < 3 {
			continue
		}
		version, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			continue
		}
		name := strings.Join(fields[:len(fields)-2], " ")
		if name == "docker-desktop" || name == "docker-desktop-data" {
			return "", 0
		}
		return name, version
	}
	return "", 0
}

// decode turns wsl.exe output into a string. It recognises a UTF-16LE
// BOM, a UTF-8 BOM, and BOM-less UTF-16LE (ASCII text encoded that way
// has a zero byte among its first two); anything else is treated as
// UTF-8.
func decode(out []byte) string {
	switch {
	case len(out) >= 2 && out[0] == 0xff && out[1] == 0xfe:
		return utf16String(out[2:])
	case len(out) >= 3 && out[0] == 0xef && out[1] == 0xbb && out[2] == 0xbf:
		return string(out[3:])
	case len(out) >= 2 && (out[0] == 0 || out[1] == 0):
		return utf16String(out)
	default:
		return string(out)
	}
}

func utf16String(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u))
}

// Nudge returns the one-time hint text and whether it should be shown.
// It shows only on a Windows host that is not already inside WSL, and
// only while markerPath does not exist; call MarkShown after printing
// it. now is accepted for callers that log the hint.
func Nudge(goos string, s State, markerPath string, now time.Time) (string, bool) {
	if goos != "windows" || s.Inside {
		return "", false
	}
	if _, err := os.Stat(markerPath); err == nil {
		return "", false
	}
	return nudgeText(s), true
}

func nudgeText(s State) string {
	var b strings.Builder
	b.WriteString("lt tip: run lt from inside WSL2 so agent commands stay in Linux,\n")
	b.WriteString("away from Windows files.\n")
	switch {
	case !s.Installed:
		b.WriteString("Install WSL2 with: wsl --install\n")
		b.WriteString("Then reboot, and start lt from inside your distro.\n")
	case s.Ollama == "running":
		fmt.Fprintf(&b, "Ollama is already running in %s.\n", s.Distro)
		fmt.Fprintf(&b, "Start lt there with: wsl -d %s -- lt\n", s.Distro)
	case s.Ollama == "installed":
		fmt.Fprintf(&b, "Ollama is in %s but not serving.\n", s.Distro)
		fmt.Fprintf(&b, "Start it with: wsl -d %s -- ollama serve\n", s.Distro)
	default:
		fmt.Fprintf(&b, "No Ollama server answers in %s.\n", s.Distro)
		b.WriteString("Install Ollama there, then start lt from inside the distro.\n")
	}
	b.WriteString("This hint is optional and shows only once.\n")
	return b.String()
}

// MarkShown writes now (RFC 3339, UTC) to markerPath so the nudge is
// not shown again. It creates missing parent folders with mode 0o700
// and the marker with mode 0o600, via a temporary file renamed into
// place. Callers may ignore the error and continue.
func MarkShown(markerPath string, now time.Time) error {
	dir := filepath.Dir(markerPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create marker folder: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".wsl-nudge-*")
	if err != nil {
		return fmt.Errorf("create marker temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.WriteString(now.UTC().Format(time.RFC3339)); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write marker: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close marker: %w", err)
	}
	if err := os.Rename(name, markerPath); err != nil {
		return fmt.Errorf("replace marker: %w", err)
	}
	return nil
}
