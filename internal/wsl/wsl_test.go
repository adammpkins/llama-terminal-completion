package wsl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

const listV2 = "  NAME            STATE           VERSION\n* Ubuntu          Running         2\n  Debian          Stopped         1\n"

func utf16le(s string, bom bool) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2+2)
	if bom {
		b = append(b, 0xff, 0xfe)
	}
	for _, r := range u {
		b = append(b, byte(r), byte(r>>8))
	}
	return b
}

type call struct {
	name string
	args []string
}

func stubRun(t *testing.T, replies ...any) *[]call {
	t.Helper()
	old := runFunc
	calls := &[]call{}
	runFunc = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		*calls = append(*calls, call{name: name, args: args})
		if len(replies) == 0 {
			return nil, errors.New("no reply configured")
		}
		r := replies[0]
		replies = replies[1:]
		switch v := r.(type) {
		case error:
			return nil, v
		case []byte:
			return v, nil
		case string:
			return []byte(v), nil
		}
		return nil, errors.New("bad reply type")
	}
	t.Cleanup(func() { runFunc = old })
	return calls
}

func stubGoos(t *testing.T, goos string) {
	t.Helper()
	old := goosFunc
	goosFunc = func() string { return goos }
	t.Cleanup(func() { goosFunc = old })
}

func stubProc(t *testing.T, content string, err error) {
	t.Helper()
	old := readProcVersionFunc
	readProcVersionFunc = func() (string, error) { return content, err }
	t.Cleanup(func() { readProcVersionFunc = old })
}

func TestParseList(t *testing.T) {
	cases := []struct {
		name        string
		out         []byte
		wantDistro  string
		wantVersion int
	}{
		{"utf16le with bom", utf16le(listV2, true), "Ubuntu", 2},
		{"utf16le without bom", utf16le(listV2, false), "Ubuntu", 2},
		{"utf8", []byte(listV2), "Ubuntu", 2},
		{"utf8 with bom", append([]byte{0xef, 0xbb, 0xbf}, []byte(listV2)...), "Ubuntu", 2},
		{"crlf line endings", []byte(strings.ReplaceAll(listV2, "\n", "\r\n")), "Ubuntu", 2},
		{"name with space", []byte("  NAME            STATE           VERSION\n* My Distro       Running         2\n"), "My Distro", 2},
		{"version 1", []byte("  NAME            STATE           VERSION\n* Ubuntu          Stopped         1\n"), "Ubuntu", 1},
		{"docker desktop default", []byte("  NAME            STATE           VERSION\n* docker-desktop  Running         2\n  Ubuntu          Stopped         2\n"), "", 0},
		{"docker desktop data default", []byte("  NAME            STATE           VERSION\n* docker-desktop-data Running     2\n  Ubuntu          Stopped         2\n"), "", 0},
		{"no default marker", []byte("  NAME            STATE           VERSION\n  Ubuntu          Stopped         2\n"), "", 0},
		{"empty", nil, "", 0},
		{"garbage", []byte("hello world\n"), "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDistro, gotVersion := ParseList(tc.out)
			if gotDistro != tc.wantDistro || gotVersion != tc.wantVersion {
				t.Fatalf("ParseList = (%q, %d), want (%q, %d)", gotDistro, gotVersion, tc.wantDistro, tc.wantVersion)
			}
		})
	}
}

func TestDetectWindows(t *testing.T) {
	cases := []struct {
		name      string
		replies   []any
		want      State
		wantCalls int
	}{
		{
			name:      "wsl2 with ollama running",
			replies:   []any{[]byte(listV2), `{"version":"0.11.7"}`},
			want:      State{Installed: true, Distro: "Ubuntu", Ollama: "running"},
			wantCalls: 2,
		},
		{
			name:      "wsl2 with ollama installed only",
			replies:   []any{[]byte(listV2), "/usr/local/bin/ollama\n"},
			want:      State{Installed: true, Distro: "Ubuntu", Ollama: "installed"},
			wantCalls: 2,
		},
		{
			name:      "wsl2 without ollama",
			replies:   []any{[]byte(listV2), errors.New("exit status 1")},
			want:      State{Installed: true, Distro: "Ubuntu"},
			wantCalls: 2,
		},
		{
			name:      "wsl1 default",
			replies:   []any{[]byte("  NAME            STATE           VERSION\n* Ubuntu          Stopped         1\n")},
			want:      State{Distro: "Ubuntu"},
			wantCalls: 1,
		},
		{
			name:      "wsl missing",
			replies:   []any{errors.New("executable file not found")},
			want:      State{},
			wantCalls: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubGoos(t, "windows")
			calls := stubRun(t, tc.replies...)
			got := Detect(context.Background())
			if got != tc.want {
				t.Fatalf("Detect = %+v, want %+v", got, tc.want)
			}
			if len(*calls) != tc.wantCalls {
				t.Fatalf("runFunc called %d times, want %d", len(*calls), tc.wantCalls)
			}
		})
	}
}

func TestDetectCallArgs(t *testing.T) {
	stubGoos(t, "windows")
	calls := stubRun(t, []byte(listV2), `{"version":"0.11.7"}`)
	_ = Detect(context.Background())
	want := []call{
		{"wsl.exe", []string{"--list", "--verbose"}},
		{"wsl.exe", []string{"-d", "Ubuntu", "--", "sh", "-c", "curl -s -m 2 http://localhost:11434/api/version || command -v ollama"}},
	}
	got := *calls
	if len(got) != len(want) {
		t.Fatalf("got %d calls, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].name != want[i].name || strings.Join(got[i].args, " ") != strings.Join(want[i].args, " ") {
			t.Fatalf("call %d = %s %v, want %s %v", i, got[i].name, got[i].args, want[i].name, want[i].args)
		}
	}
}

func TestDetectInside(t *testing.T) {
	cases := []struct {
		name string
		goos string
		proc string
		err  error
		want bool
	}{
		{"wsl kernel", "linux", "Linux version 5.15.153.1-microsoft-standard-WSL2 (oeab@host)", nil, true},
		{"uppercase microsoft", "linux", "Linux version 6.6.87.2-MICROSOFT-standard-WSL2", nil, true},
		{"plain linux", "linux", "Linux version 6.8.0-40-generic (buildd@lcy02)", nil, false},
		{"macos", "darwin", "Darwin Kernel Version 23.0.0", nil, false},
		{"proc unreadable", "linux", "", errors.New("open /proc/version: no such file or directory"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubGoos(t, tc.goos)
			stubProc(t, tc.proc, tc.err)
			calls := stubRun(t)
			got := Detect(context.Background())
			if got.Inside != tc.want {
				t.Fatalf("Detect().Inside = %v, want %v", got.Inside, tc.want)
			}
			if len(*calls) != 0 {
				t.Fatalf("runFunc called on non-windows host: %v", *calls)
			}
		})
	}
}

const nudgeWhy = "lt tip: run lt from inside WSL2 so agent commands stay in Linux,\naway from Windows files.\n"

var (
	nudgeNoWSL = nudgeWhy +
		"Install WSL2 with: wsl --install\n" +
		"Then reboot, and start lt from inside your distro.\n" +
		"This hint is optional and shows only once.\n"
	nudgeNoOllama = nudgeWhy +
		"No Ollama server answers in Ubuntu.\n" +
		"Install Ollama there, then start lt from inside the distro.\n" +
		"This hint is optional and shows only once.\n"
	nudgeOllamaInstalled = nudgeWhy +
		"Ollama is in Ubuntu but not serving.\n" +
		"Start it with: wsl -d Ubuntu -- ollama serve\n" +
		"This hint is optional and shows only once.\n"
	nudgeOllamaRunning = nudgeWhy +
		"Ollama is already running in Ubuntu.\n" +
		"Start lt there with: wsl -d Ubuntu -- lt\n" +
		"This hint is optional and shows only once.\n"
)

func TestNudge(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name         string
		goos         string
		state        State
		markerExists bool
		wantShow     bool
		wantText     string
	}{
		{"shows on windows without wsl", "windows", State{}, false, true, nudgeNoWSL},
		{"hidden on linux", "linux", State{Installed: true, Distro: "Ubuntu", Ollama: "running"}, false, false, ""},
		{"hidden inside wsl", "windows", State{Inside: true}, false, false, ""},
		{"hidden after marker", "windows", State{}, true, false, ""},
		{"wsl without ollama", "windows", State{Installed: true, Distro: "Ubuntu"}, false, true, nudgeNoOllama},
		{"wsl with ollama installed", "windows", State{Installed: true, Distro: "Ubuntu", Ollama: "installed"}, false, true, nudgeOllamaInstalled},
		{"wsl with ollama running", "windows", State{Installed: true, Distro: "Ubuntu", Ollama: "running"}, false, true, nudgeOllamaRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "wsl-nudge.txt")
			if tc.markerExists {
				if err := os.WriteFile(marker, []byte("2026-01-01T00:00:00Z"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			text, show := Nudge(tc.goos, tc.state, marker, now)
			if show != tc.wantShow || text != tc.wantText {
				t.Fatalf("Nudge = (%q, %v), want (%q, %v)", text, show, tc.wantText, tc.wantShow)
			}
			if !show {
				return
			}
			if strings.Contains(text, "!") {
				t.Fatalf("nudge contains '!': %q", text)
			}
			if n := len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")); n > 6 {
				t.Fatalf("nudge has %d lines, want at most 6", n)
			}
		})
	}
}

func TestNudgeShownOnce(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "nested", "wsl-nudge.txt")
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	if _, show := Nudge("windows", State{}, marker, now); !show {
		t.Fatal("first Nudge did not show")
	}
	if err := MarkShown(marker, now); err != nil {
		t.Fatalf("MarkShown: %v", err)
	}
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if string(b) != "2026-12-29T12:00:00Z" {
		t.Fatalf("marker = %q, want RFC 3339 UTC of now", b)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	if fi, err := os.Stat(filepath.Dir(marker)); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, want 0700", fi.Mode().Perm())
	}
	if fi, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode = %v, want 0600", fi.Mode().Perm())
	}
	if _, show := Nudge("windows", State{}, marker, now); show {
		t.Fatal("second Nudge showed again")
	}
}

func TestMarkShownOverwrites(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(marker, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := MarkShown(marker, now); err != nil {
		t.Fatalf("MarkShown: %v", err)
	}
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "2026-01-02T03:04:05Z" {
		t.Fatalf("marker = %q, want overwritten time", b)
	}
}

func TestMarkShownBlocked(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := MarkShown(filepath.Join(blocker, "marker"), time.Now())
	if err == nil {
		t.Fatal("MarkShown succeeded where a file blocks the folder")
	}
}
