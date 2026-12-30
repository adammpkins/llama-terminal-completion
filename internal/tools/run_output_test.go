package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTruncateMiddleKeepsBothEnds(t *testing.T) {
	ws := &Workspace{MaxOutput: 300}
	if got := ws.truncateMiddle("short\n"); got != "short\n" {
		t.Errorf("short text changed: %q", got)
	}
	text := "FIRST LINE\n" + strings.Repeat("dots é\n", 500) + "3 tests failed\n"
	got := ws.truncateMiddle(text)
	if !strings.HasPrefix(got, "FIRST LINE\n") || !strings.HasSuffix(got, "3 tests failed\n") {
		t.Errorf("an end is missing: %q", got)
	}
	if !strings.Contains(got, "... [truncated ") || len(got) > 300+80 || !utf8.ValidString(got) {
		t.Errorf("%d bytes: %q", len(got), got)
	}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if line != "FIRST LINE" && line != "dots é" && line != "3 tests failed" && !strings.HasPrefix(line, "... [truncated ") {
			t.Errorf("a line was cut in half: %q", line)
		}
	}
	// The end says how it went, so it gets more room than the beginning.
	at := strings.Index(got, "... [truncated ")
	if at > len(got)-at {
		t.Errorf("%d bytes before the cut, %d after it", at, len(got)-at)
	}
	one := ws.truncateMiddle(strings.Repeat("é", 1000))
	if !utf8.ValidString(one) || len(one) > 300+80 || !strings.HasPrefix(one, "é") || !strings.HasSuffix(one, "é") {
		t.Errorf("one long line: %q", one)
	}
}

func TestRunCommandShowsTheEndOfLongOutput(t *testing.T) {
	dir := t.TempDir()
	text := "FIRST\n" + strings.Repeat("ok\n", 1000) + "VERDICT\n"
	if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &runCommandTool{ws: &Workspace{Root: dir, MaxOutput: 400}}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"cat report.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "FIRST") || !strings.Contains(out, "VERDICT") {
		t.Errorf("got %q", out)
	}
}

func TestRunCommandStopsAfterItsTime(t *testing.T) {
	for name, c := range map[string]struct {
		ws   Workspace
		args string
	}{
		"default of the workspace": {Workspace{CommandTimeout: time.Second}, `{"command":"echo started; sleep 60"}`},
		"asked for by the model":   {Workspace{}, `{"command":"echo started; sleep 60","timeout_s":1}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c.ws.Root = t.TempDir()
			start := time.Now()
			out, err := (&runCommandTool{ws: &c.ws}).Execute(context.Background(), json.RawMessage(c.args))
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("took %v", took)
			}
			if err == nil || !strings.Contains(err.Error(), "stopped after 1s") || !strings.Contains(err.Error(), "timeout_s") {
				t.Errorf("err = %v", err)
			}
			_ = out
		})
	}
}

// When the user stops the run, that is not a time limit.
func TestRunCommandCancelledByTheUser(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := (&runCommandTool{ws: &Workspace{Root: t.TempDir()}}).Execute(ctx, json.RawMessage(`{"command":"sleep 60"}`))
	if err == nil || strings.Contains(err.Error(), "stopped after") {
		t.Errorf("err = %v", err)
	}
}

func TestCommandTimeoutLimits(t *testing.T) {
	ws := &Workspace{}
	for asked, want := range map[int]time.Duration{0: 2 * time.Minute, 5: 5 * time.Second, 600: 10 * time.Minute, 99999: 10 * time.Minute} {
		if got := ws.commandTimeout(asked); got != want {
			t.Errorf("commandTimeout(%d) = %v, want %v", asked, got, want)
		}
	}
	if _, err := (&runCommandTool{ws: ws}).Execute(context.Background(), json.RawMessage(`{"command":"echo x","timeout_s":-1}`)); err == nil {
		t.Error("a negative time limit was accepted")
	}
}

func TestStoppedCommandSaysSo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := (&runCommandTool{ws: &Workspace{Root: t.TempDir()}}).Execute(ctx, json.RawMessage(`{"command":"sleep 30"}`))
	if err == nil || !strings.Contains(err.Error(), "the user stopped") {
		t.Errorf("err = %v", err)
	}
}
