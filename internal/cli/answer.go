package cli

import "github.com/adammpkins/llama-terminal-completion/internal/shellrun"

// stdoutIsScreen can be replaced in tests.
var stdoutIsScreen = isTerminalOutput

// answerText prepares a model's words for standard output. A file or another
// program gets them unchanged; a terminal must not obey what is in them.
func answerText(s string) string {
	if !stdoutIsScreen() {
		return s
	}
	return shellrun.Display(s)
}
