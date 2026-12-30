package cli

import "os"

// isTerminalOutput returns true if stdout is a terminal
func isTerminalOutput() bool {
	fileInfo, _ := os.Stdout.Stat()
	return (fileInfo.Mode() & os.ModeCharDevice) != 0
}
