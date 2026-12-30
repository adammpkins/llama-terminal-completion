package shellrun

import (
	"context"
	"strings"
	"testing"
)

func TestSlashNote(t *testing.T) {
	bash := gitBash()
	if bash == "" {
		t.Skip("no Git Bash")
	}
	for command, want := range map[string]bool{"cmd /c dir": true, "CMD.exe /C dir": true, "cmd //c dir": false, "ls /c": false} {
		if got := SlashNote(command, bash) != ""; got != want {
			t.Errorf("%s: %v", command, got)
		}
	}
	// The note is true: the one form fails and the other works.
	if out, _ := RunCapture(context.Background(), "cmd /c 'echo it-ran' </dev/null", bash); strings.Contains(out, "it-ran") {
		t.Errorf("cmd /c works now: %q", out)
	}
	if out, _ := RunCapture(context.Background(), "cmd //c 'echo it-ran' </dev/null", bash); !strings.Contains(out, "it-ran") {
		t.Errorf("cmd //c: %q", out)
	}
}
