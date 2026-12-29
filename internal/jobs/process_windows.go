package jobs

import (
	"os/exec"
	"strconv"
	"syscall"
)

const (
	queryLimitedInformation = 0x1000
	stillActive             = 259
	createNoWindow          = 0x08000000
)

// Identity tells a process from a later one that got the same number: it is
// the time the process started, or "" when there is no such process.
func Identity(pid int) string {
	if pid <= 0 {
		return ""
	}
	h, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	// A handle somebody still holds keeps the entry of an ended process.
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil || code != stillActive {
		return ""
	}
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return ""
	}
	return strconv.FormatInt(created.Nanoseconds(), 10)
}

// Detach makes cmd outlive this program and its terminal.
func Detach(cmd *exec.Cmd) {
	// Its own hidden console, which the programs it starts share: without one
	// each of them would open a window.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
}

// Kill ends a detached process and everything it started.
func Kill(pid int) error {
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}
