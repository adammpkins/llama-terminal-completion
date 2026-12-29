package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

type stubFileInfo struct{ mode os.FileMode }

func (f stubFileInfo) Name() string       { return "" }
func (f stubFileInfo) Size() int64        { return 0 }
func (f stubFileInfo) Mode() os.FileMode  { return f.mode }
func (f stubFileInfo) ModTime() time.Time { return time.Time{} }
func (f stubFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f stubFileInfo) Sys() any           { return nil }

func setLookPath(t *testing.T, found map[string]string) {
	t.Helper()
	orig := lookPathFunc
	lookPathFunc = func(name string) (string, error) {
		if p, ok := found[name]; ok {
			return p, nil
		}
		return "", fmt.Errorf("%s not found", name)
	}
	t.Cleanup(func() { lookPathFunc = orig })
}

func setStat(t *testing.T, files map[string]os.FileMode) {
	t.Helper()
	orig := statFunc
	statFunc = func(name string) (os.FileInfo, error) {
		mode, ok := files[name]
		if !ok {
			return nil, os.ErrNotExist
		}
		return stubFileInfo{mode: mode}, nil
	}
	t.Cleanup(func() { statFunc = orig })
}

func setGOOS(t *testing.T, goos string) {
	t.Helper()
	orig := osGOOSFunc
	osGOOSFunc = func() string { return goos }
	t.Cleanup(func() { osGOOSFunc = orig })
}

func setExec(t *testing.T, fn func(context.Context, string, ...string) (string, string, error)) {
	t.Helper()
	orig := execCommandFunc
	execCommandFunc = fn
	t.Cleanup(func() { execCommandFunc = orig })
}

func wantFFmpeg(format, input, wav string, seconds int) []string {
	return []string{"-f", format, "-i", input, "-hide_banner", "-loglevel", "error", "-y", "-t", fmt.Sprint(seconds), "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav}
}

func TestRecordArgsFFmpegWindows(t *testing.T) {
	got, err := RecordArgs(Tools{Recorder: "ffmpeg"}, "windows", "Microphone Array (USB)", "rec.wav", 30)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := wantFFmpeg("dshow", "audio=Microphone Array (USB)", "rec.wav", 30)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

func TestRecordArgsFFmpegWindowsRequiresDevice(t *testing.T) {
	_, err := RecordArgs(Tools{Recorder: "ffmpeg"}, "windows", "", "rec.wav", 5)
	if err == nil {
		t.Fatal("expected an error for a missing device on windows")
	}
	for _, part := range []string{"device", "-list_devices true -f dshow"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not mention %q", err, part)
		}
	}
}

func TestRecordArgsFFmpegDarwin(t *testing.T) {
	cases := []struct{ device, input string }{{"", ":0"}, {"2", ":2"}}
	for _, c := range cases {
		got, err := RecordArgs(Tools{Recorder: "ffmpeg"}, "darwin", c.device, "rec.wav", 5)
		if err != nil {
			t.Fatalf("device %q: unexpected error: %v", c.device, err)
		}
		want := wantFFmpeg("avfoundation", c.input, "rec.wav", 5)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("device %q: args = %v, want %v", c.device, got, want)
		}
	}
}

func TestRecordArgsFFmpegLinux(t *testing.T) {
	cases := []struct{ device, input string }{{"", "default"}, {"plughw:1,0", "plughw:1,0"}}
	for _, c := range cases {
		got, err := RecordArgs(Tools{Recorder: "ffmpeg"}, "linux", c.device, "rec.wav", 7)
		if err != nil {
			t.Fatalf("device %q: unexpected error: %v", c.device, err)
		}
		want := wantFFmpeg("alsa", c.input, "rec.wav", 7)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("device %q: args = %v, want %v", c.device, got, want)
		}
	}
}

func TestRecordArgsSox(t *testing.T) {
	got, err := RecordArgs(Tools{Recorder: "sox"}, "linux", "", "rec.wav", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"-d", "-r", "16000", "-c", "1", "-b", "16", "rec.wav", "trim", "0", "10"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

func TestRecordArgsArecord(t *testing.T) {
	got, err := RecordArgs(Tools{Recorder: "arecord"}, "linux", "", "rec.wav", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"-f", "S16_LE", "-r", "16000", "-c", "1", "-d", "10", "rec.wav"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

func TestRecordArgsSecondsRange(t *testing.T) {
	tt := Tools{Recorder: "sox"}
	for _, seconds := range []int{0, -1, 601} {
		if _, err := RecordArgs(tt, "linux", "", "rec.wav", seconds); err == nil {
			t.Errorf("seconds %d: expected an error", seconds)
		}
	}
	for _, seconds := range []int{1, 600} {
		if _, err := RecordArgs(tt, "linux", "", "rec.wav", seconds); err != nil {
			t.Errorf("seconds %d: unexpected error: %v", seconds, err)
		}
	}
}

func TestRecordArgsUnknownRecorder(t *testing.T) {
	_, err := RecordArgs(Tools{Recorder: "pactl"}, "linux", "", "rec.wav", 5)
	if err == nil || !strings.Contains(err.Error(), "unknown recorder") {
		t.Errorf("err = %v, want unknown recorder error", err)
	}
}

func TestTranscribeArgs(t *testing.T) {
	tt := Tools{ModelPath: "/models/ggml-base.en.bin"}
	got := TranscribeArgs(tt, "rec.wav", "")
	want := []string{"-m", "/models/ggml-base.en.bin", "-f", "rec.wav", "-nt", "-np", "-l", "auto"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("empty language: args = %v, want %v", got, want)
	}
	got = TranscribeArgs(tt, "rec.wav", "en")
	want[len(want)-1] = "en"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("language en: args = %v, want %v", got, want)
	}
}

func TestFindSuccess(t *testing.T) {
	setLookPath(t, map[string]string{
		"whisper-cli": `C:\tools\whisper\whisper-cli.exe`,
		"whisper-cpp": `C:\tools\other\whisper-cpp.exe`,
		"ffmpeg":      `C:\tools\ffmpeg\ffmpeg.exe`,
		"sox":         `C:\tools\sox\sox.exe`,
	})
	setStat(t, map[string]os.FileMode{`C:\models\ggml-base.en.bin`: 0o600})
	got, err := Find(`C:\models\ggml-base.en.bin`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Tools{
		Recorder:     "ffmpeg",
		RecorderPath: `C:\tools\ffmpeg\ffmpeg.exe`,
		WhisperPath:  `C:\tools\whisper\whisper-cli.exe`,
		ModelPath:    `C:\models\ggml-base.en.bin`,
	}
	if got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
}

func TestFindFallsBackToLaterNames(t *testing.T) {
	setLookPath(t, map[string]string{
		"whisper.cpp": "/opt/whisper/whisper.cpp",
		"sox":         "/usr/bin/sox",
	})
	setStat(t, map[string]os.FileMode{"/opt/models/base.bin": 0o600})
	got, err := Find("/opt/models/base.bin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Tools{
		Recorder:     "sox",
		RecorderPath: "/usr/bin/sox",
		WhisperPath:  "/opt/whisper/whisper.cpp",
		ModelPath:    "/opt/models/base.bin",
	}
	if got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
}

func TestFindArecordOnlyOnLinux(t *testing.T) {
	setLookPath(t, map[string]string{
		"whisper-cli": "/usr/bin/whisper-cli",
		"arecord":     "/usr/bin/arecord",
	})
	setStat(t, map[string]os.FileMode{"/m.bin": 0o600})

	setGOOS(t, "linux")
	got, err := Find("/m.bin")
	if err != nil {
		t.Fatalf("linux: unexpected error: %v", err)
	}
	if got.Recorder != "arecord" || got.RecorderPath != "/usr/bin/arecord" {
		t.Errorf("linux: got Recorder %q %q, want arecord /usr/bin/arecord", got.Recorder, got.RecorderPath)
	}

	setGOOS(t, "darwin")
	_, err = Find("/m.bin")
	if err == nil {
		t.Fatal("darwin: expected an error, arecord must not be used off linux")
	}
	if !strings.Contains(err.Error(), "install ffmpeg") {
		t.Errorf("darwin: error %q does not mention installing ffmpeg", err)
	}
}

func TestFindMissingWhisper(t *testing.T) {
	setLookPath(t, map[string]string{"ffmpeg": "/usr/bin/ffmpeg"})
	setStat(t, map[string]os.FileMode{"/m.bin": 0o600})
	_, err := Find("/m.bin")
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "whisper.cpp project") {
		t.Errorf("error %q does not mention the whisper.cpp project", msg)
	}
	if strings.Contains(msg, "install ffmpeg") {
		t.Errorf("error %q also reports the recorder missing", msg)
	}
}

func TestFindMissingRecorder(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli"})
	setStat(t, map[string]os.FileMode{"/m.bin": 0o600})
	_, err := Find("/m.bin")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{"winget install Gyan.FFmpeg", "brew install ffmpeg", "apt install ffmpeg"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestFindModelNotFound(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli", "ffmpeg": "/usr/bin/ffmpeg"})
	setStat(t, map[string]os.FileMode{"/other.bin": 0o600})
	_, err := Find("/nope.bin")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{"/nope.bin", "ggml-base.en.bin"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestFindModelIsDirectory(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli", "ffmpeg": "/usr/bin/ffmpeg"})
	setStat(t, map[string]os.FileMode{"/models": 0o700 | os.ModeDir})
	_, err := Find("/models")
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("err = %v, want not-a-regular-file error", err)
	}
}

func TestFindNoModel(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli", "ffmpeg": "/usr/bin/ffmpeg"})
	t.Setenv("LT_WHISPER_MODEL", "")
	_, err := Find("")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{"LT_WHISPER_MODEL", "ggml-base.en.bin"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestFindModelFromEnv(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli", "ffmpeg": "/usr/bin/ffmpeg"})
	setStat(t, map[string]os.FileMode{"/env/model.bin": 0o600})
	t.Setenv("LT_WHISPER_MODEL", "/env/model.bin")
	got, err := Find("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ModelPath != "/env/model.bin" {
		t.Errorf("ModelPath = %q, want /env/model.bin", got.ModelPath)
	}
}

func TestFindModelArgBeatsEnv(t *testing.T) {
	setLookPath(t, map[string]string{"whisper-cli": "/usr/bin/whisper-cli", "ffmpeg": "/usr/bin/ffmpeg"})
	setStat(t, map[string]os.FileMode{"/arg.bin": 0o600, "/env.bin": 0o600})
	t.Setenv("LT_WHISPER_MODEL", "/env.bin")
	got, err := Find("/arg.bin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ModelPath != "/arg.bin" {
		t.Errorf("ModelPath = %q, want /arg.bin", got.ModelPath)
	}
}

func TestFindListsEverythingMissing(t *testing.T) {
	setLookPath(t, nil)
	t.Setenv("LT_WHISPER_MODEL", "")
	_, err := Find("")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{"whisper.cpp project", "winget install Gyan.FFmpeg", "LT_WHISPER_MODEL"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestCleanTranscriptJoinsLinesWithSingleSpaces(t *testing.T) {
	got := CleanTranscript("  hello world \n\nsecond line\n")
	want := "hello world second line"
	if got != want {
		t.Errorf("CleanTranscript = %q, want %q", got, want)
	}
}

func TestCleanTranscriptDropsTimestamps(t *testing.T) {
	in := "[00:00:00.000 --> 00:00:02.000] Hello world\n[00:00:02.000 --> 00:00:04.000]\n[01:02:03.456 --> 01:02:09.789] Second part\n"
	got := CleanTranscript(in)
	want := "Hello world Second part"
	if got != want {
		t.Errorf("CleanTranscript = %q, want %q", got, want)
	}
}

func TestCleanTranscriptDropsWholeLineMarks(t *testing.T) {
	for _, mark := range []string{"[BLANK_AUDIO]", "(music)", "[Music]", "[blank_audio]"} {
		got := CleanTranscript("speech here\n" + mark + "\nmore speech\n")
		want := "speech here more speech"
		if got != want {
			t.Errorf("mark %q: got %q, want %q", mark, got, want)
		}
	}
}

func TestCleanTranscriptKeepsEmbeddedMarks(t *testing.T) {
	in := "I heard [BLANK_AUDIO] in the file\n(music) plays softly\n"
	got := CleanTranscript(in)
	want := "I heard [BLANK_AUDIO] in the file (music) plays softly"
	if got != want {
		t.Errorf("CleanTranscript = %q, want %q", got, want)
	}
}

func TestCleanTranscriptEmpty(t *testing.T) {
	for _, in := range []string{"", "   \n\n  ", "[BLANK_AUDIO]\n", "[00:00:00.000 --> 00:00:01.000]\n"} {
		if got := CleanTranscript(in); got != "" {
			t.Errorf("CleanTranscript(%q) = %q, want empty", in, got)
		}
	}
}

func TestCleanTranscriptHandlesCRLF(t *testing.T) {
	if got := CleanTranscript("one\r\ntwo\r\n"); got != "one two" {
		t.Errorf("CleanTranscript = %q, want %q", got, "one two")
	}
}

func TestRecordRunsRecorderWithCurrentGOOS(t *testing.T) {
	setGOOS(t, "darwin")
	var gotName string
	var gotArgs []string
	setExec(t, func(_ context.Context, name string, args ...string) (string, string, error) {
		gotName = name
		gotArgs = args
		return "", "", nil
	})
	tt := Tools{Recorder: "ffmpeg", RecorderPath: "/opt/homebrew/bin/ffmpeg"}
	if err := Record(context.Background(), tt, "", "rec.wav", 5); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotName != "/opt/homebrew/bin/ffmpeg" {
		t.Errorf("program = %q, want /opt/homebrew/bin/ffmpeg", gotName)
	}
	want := wantFFmpeg("avfoundation", ":0", "rec.wav", 5)
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("args = %v, want %v", gotArgs, want)
	}
}

func TestRecordPropagatesArgumentErrors(t *testing.T) {
	setExec(t, func(context.Context, string, ...string) (string, string, error) {
		t.Error("exec must not run when the arguments are invalid")
		return "", "", nil
	})
	tt := Tools{Recorder: "ffmpeg", RecorderPath: "/usr/bin/ffmpeg"}
	if err := Record(context.Background(), tt, "", "rec.wav", 0); err == nil {
		t.Fatal("expected an error for seconds = 0")
	}
}

func TestRecordFailureCarriesStderrTail(t *testing.T) {
	setExec(t, func(context.Context, string, ...string) (string, string, error) {
		return "", strings.Repeat("a", 600) + "final-error", fmt.Errorf("exit status 1")
	})
	tt := Tools{Recorder: "sox", RecorderPath: "/usr/bin/sox"}
	err := Record(context.Background(), tt, "", "rec.wav", 5)
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, part := range []string{"record:", "exit status 1", "final-error"} {
		if !strings.Contains(msg, part) {
			t.Errorf("error %q does not contain %q", msg, part)
		}
	}
	if strings.Contains(msg, strings.Repeat("a", 501)) {
		t.Error("error carries more than the last 500 bytes of stderr")
	}
}

func TestTranscribeReturnsCleanedText(t *testing.T) {
	var gotName string
	var gotArgs []string
	setExec(t, func(_ context.Context, name string, args ...string) (string, string, error) {
		gotName = name
		gotArgs = args
		return "[00:00:00.000 --> 00:00:02.000] Hello world\n[BLANK_AUDIO]\n[00:00:02.000 --> 00:00:04.000] How are you?\n", "", nil
	})
	tt := Tools{WhisperPath: "/opt/whisper/whisper-cli", ModelPath: "/opt/models/base.bin"}
	got, err := Transcribe(context.Background(), tt, "rec.wav", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "Hello world How are you?" {
		t.Errorf("transcript = %q", got)
	}
	if gotName != "/opt/whisper/whisper-cli" {
		t.Errorf("program = %q, want /opt/whisper/whisper-cli", gotName)
	}
	want := []string{"-m", "/opt/models/base.bin", "-f", "rec.wav", "-nt", "-np", "-l", "auto"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("args = %v, want %v", gotArgs, want)
	}
}

func TestTranscribePassesLanguage(t *testing.T) {
	var gotArgs []string
	setExec(t, func(_ context.Context, _ string, args ...string) (string, string, error) {
		gotArgs = args
		return "hi\n", "", nil
	})
	tt := Tools{WhisperPath: "/w", ModelPath: "/m.bin"}
	if _, err := Transcribe(context.Background(), tt, "rec.wav", "en"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"-m", "/m.bin", "-f", "rec.wav", "-nt", "-np", "-l", "en"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("args = %v, want %v", gotArgs, want)
	}
}

func TestTranscribeNoSpeech(t *testing.T) {
	for _, stdout := range []string{"", "[BLANK_AUDIO]\n", "(music)\n"} {
		setExec(t, func(context.Context, string, ...string) (string, string, error) {
			return stdout, "", nil
		})
		tt := Tools{WhisperPath: "/w", ModelPath: "/m.bin"}
		_, err := Transcribe(context.Background(), tt, "rec.wav", "")
		if err == nil || !strings.Contains(err.Error(), "no speech was heard") {
			t.Errorf("stdout %q: err = %v, want no-speech error", stdout, err)
		}
	}
}

func TestTranscribeFailureCarriesStderrTail(t *testing.T) {
	setExec(t, func(context.Context, string, ...string) (string, string, error) {
		return "", strings.Repeat("b", 700) + "model-missing", fmt.Errorf("exit status 2")
	})
	tt := Tools{WhisperPath: "/w", ModelPath: "/gone.bin"}
	_, err := Transcribe(context.Background(), tt, "rec.wav", "")
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, part := range []string{"transcribe:", "exit status 2", "model-missing"} {
		if !strings.Contains(msg, part) {
			t.Errorf("error %q does not contain %q", msg, part)
		}
	}
	if strings.Contains(msg, strings.Repeat("b", 501)) {
		t.Error("error carries more than the last 500 bytes of stderr")
	}
}

// TestDefaultExecCommandFailingProgram runs the real executor against a
// program that is guaranteed to fail (go with a bad flag). It never starts
// the test binary itself.
func TestDefaultExecCommandFailingProgram(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	stdout, stderr, err := defaultExecCommand(context.Background(), "go", "--badflag")
	if err == nil {
		t.Fatalf("expected an error, got stdout %q", stdout)
	}
	if stderr == "" {
		t.Fatal("expected stderr from the failing program")
	}
}
