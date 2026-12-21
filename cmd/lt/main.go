package main

import (
	"errors"
	"os"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/cli"
)

// run is the main entry point, separated for testability. Structured agent
// failures (see agent.FailureCode) map to their documented exit codes; every
// other error keeps the pre-existing exit 1.
func run() int {
	if err := cli.Execute(); err != nil {
		var fe *agent.FailureError
		if errors.As(err, &fe) {
			return fe.Code.ExitCode()
		}
		return 1
	}
	return 0
}

func main() {
	os.Exit(run())
}
