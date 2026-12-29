package shellrun

import (
	"os"

	"golang.org/x/sys/windows"
)

// processTree returns a function that ends p and everything it started. They
// share a job object, because the parent of a process says little on Windows:
// Git Bash starts programs through helpers that are gone at once.
func processTree(p *os.Process) (kill func() error, release func()) {
	kill, release = p.Kill, func() {}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return kill, release
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, h)
		_ = windows.CloseHandle(h)
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return kill, release
	}
	return func() error {
		_ = windows.TerminateJobObject(job, 1)
		return p.Kill()
	}, func() { _ = windows.CloseHandle(job) }
}
