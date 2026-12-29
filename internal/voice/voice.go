// Package voice records microphone audio and turns it into text with
// programs already on the machine: ffmpeg, sox or arecord for recording and
// whisper-cli (whisper.cpp) for transcription. Nothing is downloaded and
// nothing leaves the machine.
package voice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Tools names the local programs and model used for offline voice input.
type Tools struct {
	Recorder     string // "ffmpeg", "sox" or "arecord"
	RecorderPath string // resolved path of the recorder binary
	WhisperPath  string // resolved path of whisper-cli
	ModelPath    string // path of an existing ggml model file
}

// Overridable in tests.
var (
	lookPathFunc    = exec.LookPath
	statFunc        = os.Stat
	osGOOSFunc      = func() string { return runtime.GOOS }
	execCommandFunc = defaultExecCommand
)

// Find locates the local voice tools: the first of whisper-cli, whisper-cpp
// or whisper.cpp on PATH; the first available recorder (ffmpeg, sox, and
// arecord on linux); and an existing ggml model file taken from modelPath or,
// when that is empty, the LT_WHISPER_MODEL environment variable. The
// returned error lists everything missing at once, with one concrete hint
// per item.
func Find(modelPath string) (Tools, error) {
	var missing []string

	var whisperPath string
	for _, name := range []string{"whisper-cli", "whisper-cpp", "whisper.cpp"} {
		if p, err := lookPathFunc(name); err == nil {
			whisperPath = p
			break
		}
	}
	if whisperPath == "" {
		missing = append(missing, "whisper-cli not found on PATH: build or install it from the whisper.cpp project (https://github.com/ggml-org/whisper.cpp)")
	}

	recorders := []string{"ffmpeg", "sox"}
	if osGOOSFunc() == "linux" {
		recorders = append(recorders, "arecord")
	}
	var recorder, recorderPath string
	for _, name := range recorders {
		if p, err := lookPathFunc(name); err == nil {
			recorder, recorderPath = name, p
			break
		}
	}
	if recorderPath == "" {
		missing = append(missing, "no audio recorder found on PATH: install ffmpeg (Windows: winget install Gyan.FFmpeg, macOS: brew install ffmpeg, Linux: apt install ffmpeg)")
	}

	if modelPath == "" {
		modelPath = os.Getenv("LT_WHISPER_MODEL")
	}
	if modelPath == "" {
		missing = append(missing, "no whisper model: pass a model path or set LT_WHISPER_MODEL to a ggml model file such as ggml-base.en.bin (https://huggingface.co/ggerganov/whisper.cpp)")
	} else if info, err := statFunc(modelPath); err != nil {
		missing = append(missing, fmt.Sprintf("whisper model %s not found: point at an existing ggml model file such as ggml-base.en.bin", modelPath))
	} else if !info.Mode().IsRegular() {
		missing = append(missing, fmt.Sprintf("whisper model %s is not a regular file: point at a ggml model file such as ggml-base.en.bin", modelPath))
	}

	if len(missing) > 0 {
		return Tools{}, fmt.Errorf("voice setup incomplete:\n  - %s", strings.Join(missing, "\n  - "))
	}
	return Tools{Recorder: recorder, RecorderPath: recorderPath, WhisperPath: whisperPath, ModelPath: modelPath}, nil
}

// RecordArgs builds the recorder arguments for writing seconds of 16 kHz
// mono signed 16-bit WAV audio to wav. seconds must be between 1 and 600.
// With ffmpeg, windows requires an explicit microphone device name while
// darwin falls back to device 0 and linux to the ALSA default device.
func RecordArgs(t Tools, goos, device, wav string, seconds int) ([]string, error) {
	if seconds < 1 || seconds > 600 {
		return nil, fmt.Errorf("seconds must be between 1 and 600, got %d", seconds)
	}
	switch t.Recorder {
	case "ffmpeg":
		var format, input string
		switch goos {
		case "windows":
			format = "dshow"
			if device == "" {
				return nil, fmt.Errorf("a microphone device name is required on windows: run %q to list devices", "ffmpeg -hide_banner -list_devices true -f dshow -i dummy")
			}
			input = "audio=" + device
		case "darwin":
			format = "avfoundation"
			if device == "" {
				device = "0"
			}
			input = ":" + device
		default:
			format = "alsa"
			if device == "" {
				device = "default"
			}
			input = device
		}
		return []string{"-f", format, "-i", input, "-hide_banner", "-loglevel", "error", "-y", "-t", strconv.Itoa(seconds), "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav}, nil
	case "sox":
		return []string{"-d", "-r", "16000", "-c", "1", "-b", "16", wav, "trim", "0", strconv.Itoa(seconds)}, nil
	case "arecord":
		return []string{"-f", "S16_LE", "-r", "16000", "-c", "1", "-d", strconv.Itoa(seconds), wav}, nil
	default:
		return nil, fmt.Errorf("unknown recorder %q: expected ffmpeg, sox or arecord", t.Recorder)
	}
}

// TranscribeArgs builds the whisper-cli arguments to transcribe wav with the
// model in t.ModelPath. An empty language becomes "auto".
func TranscribeArgs(t Tools, wav, language string) []string {
	if language == "" {
		language = "auto"
	}
	return []string{"-m", t.ModelPath, "-f", wav, "-nt", "-np", "-l", language}
}

// defaultExecCommand runs name with args directly via exec.CommandContext
// (no shell) and returns its stdout and stderr.
func defaultExecCommand(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Ask before killing: a recorder needs a moment to finish its WAV file.
	// Windows cannot send the signal, but there Ctrl-C reaches every program
	// in the console by itself.
	cmd.Cancel = func() error {
		_ = cmd.Process.Signal(os.Interrupt)
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// Record captures seconds of microphone audio into wav using the recorder in
// t. device may be empty on darwin and linux, where the default device is
// used; on windows it is required.
func Record(ctx context.Context, t Tools, device, wav string, seconds int) error {
	args, err := RecordArgs(t, osGOOSFunc(), device, wav, seconds)
	if err != nil {
		return err
	}
	_, stderr, err := execCommandFunc(ctx, t.RecorderPath, args...)
	if err != nil {
		return fmt.Errorf("record: %w (stderr: %s)", err, stderrTail(stderr))
	}
	return nil
}

// Transcribe runs whisper-cli on wav and returns the cleaned transcript. An
// empty result is an error saying no speech was heard.
func Transcribe(ctx context.Context, t Tools, wav, language string) (string, error) {
	stdout, stderr, err := execCommandFunc(ctx, t.WhisperPath, TranscribeArgs(t, wav, language)...)
	if err != nil {
		return "", fmt.Errorf("transcribe: %w (stderr: %s)", err, stderrTail(stderr))
	}
	text := CleanTranscript(stdout)
	if text == "" {
		return "", fmt.Errorf("no speech was heard in %s", wav)
	}
	return text, nil
}

// timestampRe matches a leading whisper.cpp timestamp such as
// "[00:00:00.000 --> 00:00:02.000]".
var timestampRe = regexp.MustCompile(`^\[\d{1,2}:\d{2}:\d{2}\.\d{1,3}\s*-->\s*\d{1,2}:\d{2}:\d{2}\.\d{1,3}\]\s*`)

// nonSpeechMarks are whole-line markers whisper.cpp emits for non-speech
// audio, compared case-insensitively.
var nonSpeechMarks = map[string]struct{}{
	"[blank_audio]": {},
	"(music)":       {},
	"[music]":       {},
}

// CleanTranscript joins lines with single spaces, drops leading timestamps
// like "[00:00:00.000 --> 00:00:02.000]", and drops non-speech marks such as
// "[BLANK_AUDIO]", "(music)" or "[Music]" only when they are the whole line.
func CleanTranscript(s string) string {
	var kept []string
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		line = strings.TrimSpace(timestampRe.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		if _, ok := nonSpeechMarks[strings.ToLower(line)]; ok {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, " ")
}

// stderrTail returns the last 500 bytes of s, trimmed of surrounding
// whitespace, for use in error messages.
func stderrTail(s string) string {
	if len(s) > 500 {
		s = s[len(s)-500:]
	}
	return strings.TrimSpace(s)
}
