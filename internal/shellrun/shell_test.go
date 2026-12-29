package shellrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolveShellAlwaysFindsOneThatRuns(t *testing.T) {
	configured := filepath.Join(t.TempDir(), "myshell.exe")
	if err := os.WriteFile(configured, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ResolveShell(configured); got != configured {
		t.Errorf("a configured program that exists must be used, got %q", got)
	}
	for _, env := range []string{"", "/no/such/shell"} {
		t.Setenv("SHELL", env)
		for _, configured := range []string{"", "/no/such/zsh"} {
			out, err := RunCapture(context.Background(), "echo works", configured)
			if err != nil || strings.TrimSpace(out) != "works" {
				t.Errorf("SHELL=%q configured=%q: %q, %v", env, configured, out, err)
			}
		}
	}
}

func TestShellArgs(t *testing.T) {
	for path, want := range map[string][]string{
		"/bin/sh":                                {"-c", "x"},
		`C:\Program Files\Git\bin\bash.exe`:      {"-c", "x"},
		`C:\Program Files\PowerShell\7\pwsh.exe`: {"-NoProfile", "-Command", "x"},
		"powershell":                             {"-NoProfile", "-Command", "x"},
		`C:\Windows\System32\CMD.EXE`:            {"/C", "x"},
	} {
		if got := shellArgs(path, "x"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestPowerShellRunsAndReportsFailure(t *testing.T) {
	path, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("no pwsh here")
	}
	if out, err := RunCapture(context.Background(), "Write-Output ('a' + 'b')", path); err != nil || strings.TrimSpace(out) != "ab" {
		t.Errorf("%q, %v", out, err)
	}
	if _, err := RunCapture(context.Background(), "exit 3", path); err == nil || !strings.Contains(err.Error(), "code 3") {
		t.Errorf("err = %v, want code 3", err)
	}
	if d := Describe(path); !strings.Contains(d, "PowerShell syntax") {
		t.Errorf("the model must be told: %q", d)
	}
}

func TestRunCaptureStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := RunCapture(ctx, "sleep 20; echo late", ""); err == nil {
		t.Error("a cancelled command must return an error")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v to stop", took)
	}
}
