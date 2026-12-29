//go:build !windows

package shellrun

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// processTree returns a function that ends p and everything it started.
func processTree(p *os.Process) (kill func() error, release func()) {
	return func() error { return killTree(p) }, func() {}
}

// killTree looks the children up. In a process group of their own they would be
// easier to end, but would no longer get the Ctrl+C that ends lt itself.
func killTree(p *os.Process) error {
	// Stopped first, so that it starts nothing new while its children go.
	_ = p.Signal(syscall.SIGSTOP)
	out, _ := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	children := map[int][]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		parent, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil && pid != parent {
			children[parent] = append(children[parent], pid)
		}
	}
	for queue := children[p.Pid]; len(queue) > 0; queue = queue[1:] {
		_ = syscall.Kill(queue[0], syscall.SIGKILL)
		queue = append(queue, children[queue[0]]...)
	}
	return p.Kill()
}
