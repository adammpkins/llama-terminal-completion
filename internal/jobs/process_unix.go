//go:build !windows

package jobs

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// Identity tells a process from a later one that got the same number: it is
// the time the process started, or "" when there is no such process.
func Identity(pid int) string {
	if pid <= 0 {
		return ""
	}
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// The name in parentheses may hold anything; the state follows it, and
		// the start time is the 20th field from there.
		s := string(data)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if len(f) < 20 || f[0] == "Z" || f[0] == "X" {
			return ""
		}
		return f[19]
	}
	cmd := exec.Command("ps", "-o", "stat=,lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 || strings.HasPrefix(f[0], "Z") {
		return ""
	}
	return strings.Join(f[1:], " ")
}

// Detach makes cmd outlive this program and its terminal.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Kill ends a detached process and everything it started.
func Kill(pid int) error {
	return syscall.Kill(-pid, syscall.SIGKILL)
}
