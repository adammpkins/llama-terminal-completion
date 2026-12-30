package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// A web page or file that a model read can put these into its answer: they set
// the clipboard, hide text and reverse its direction.
const hostileText = "hi \x1b]52;c;ZXZpbA==\a\x1b[8mhidden\u009b2J\u202eend"

func assertHarmless(t *testing.T, got string) {
	t.Helper()
	if !strings.Contains(got, "hidden") {
		t.Fatalf("the text is missing: %q", got)
	}
	if i := strings.IndexAny(got, "\x1b\a\u009b\u202e"); i >= 0 {
		t.Errorf("the terminal would obey this: %q", got[i:])
	}
}

func TestAnswerTextOnAScreenAndInAPipe(t *testing.T) {
	old := stdoutIsScreen
	t.Cleanup(func() { stdoutIsScreen = old })
	stdoutIsScreen = func() bool { return true }
	assertHarmless(t, answerText(hostileText))
	stdoutIsScreen = func() bool { return false }
	if got := answerText(hostileText); got != hostileText {
		t.Errorf("a pipe must get the answer unchanged, got %q", got)
	}
}

func TestPlainAgentPrinterShowsNothingTheTerminalObeys(t *testing.T) {
	for name, e := range map[string]agent.Event{
		"answer": {Kind: agent.EventToken, Token: hostileText},
		"call":   {Kind: agent.EventToolRequested, Tool: "read_file", Args: hostileText},
		"error":  {Kind: agent.EventError, Err: errors.New(hostileText)},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			plainAgentPrinter(&out)(e)
			// lt colors the line of a call itself.
			got := strings.NewReplacer("\033[96m", "", "\033[0m", "").Replace(out.String())
			assertHarmless(t, got)
		})
	}
}

func TestSavedChatsShowNothingTheTerminalObeys(t *testing.T) {
	dir := t.TempDir()
	old := userConfigDirFunc
	t.Cleanup(func() { userConfigDirFunc = old })
	userConfigDirFunc = func() (string, error) { return dir, nil }

	msgs := []client.ChatMessage{{Role: "user\x1b[8m", Content: hostileText}}
	if err := saveSession("s", "m", msgs); err != nil {
		t.Fatal(err)
	}
	assertHarmless(t, captureStdout(t, func() {
		if err := sessionShowCmd.RunE(sessionShowCmd, []string{"s"}); err != nil {
			t.Error(err)
		}
	}))

	if err := saveConversation(&Conversation{Title: "hidden\x1b]0;x\a", Model: "m\x1b[31m", Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	got := captureStdout(t, func() {
		if err := historyListCmd.RunE(historyListCmd, nil); err != nil {
			t.Error(err)
		}
	})
	assertHarmless(t, got[strings.LastIndex(got, "─"):])
}
