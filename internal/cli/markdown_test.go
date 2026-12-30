package cli

import (
	"testing"
)

func TestIsTerminalOutput(t *testing.T) {
	// This test just ensures the function runs without panic
	// The actual result depends on the test environment
	result := isTerminalOutput()
	t.Logf("isTerminalOutput returned: %v", result)
}
