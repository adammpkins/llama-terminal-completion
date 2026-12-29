package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/voice"
)

// listenFakeTools is a fully resolvable set of voice tools for tests.
func listenFakeTools() voice.Tools {
	return voice.Tools{
		Recorder:     "ffmpeg",
		RecorderPath: "/fake/ffmpeg",
		WhisperPath:  "/fake/whisper-cli",
		ModelPath:    "/fake/ggml-base.en.bin",
	}
}

// resetListen restores the listen flags and writers after each test.
func resetListen(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		listenSeconds, listenFile, listenAsk, listenAgent, listenYes = 15, "", false, false, false
		listenModelFile, listenLanguage, listenDevice = "", "", ""
		listenStdin = nil
		listenCmd.SetOut(nil)
		listenCmd.SetErr(nil)
	})
}

// mockListenVoice replaces voice.Find/Record/Transcribe with fakes that never
// touch a microphone and returns the paths handed to the recorder. Without a
// record function the fake writes a 100-byte "recording".
func mockListenVoice(t *testing.T, transcript string, record ...func(ctx context.Context, wav string) error) *[]string {
	t.Helper()
	var rec func(ctx context.Context, wav string) error
	if len(record) > 0 {
		rec = record[0]
	}
	paths := &[]string{}
	oldFind, oldRec, oldTr := listenFindFunc, listenRecordFunc, listenTranscribeFn
	listenFindFunc = func(string) (voice.Tools, error) { return listenFakeTools(), nil }
	listenRecordFunc = func(ctx context.Context, _ voice.Tools, _, wav string, _ int) error {
		*paths = append(*paths, wav)
		if rec == nil {
			return os.WriteFile(wav, make([]byte, 100), 0o600)
		}
		return rec(ctx, wav)
	}
	listenTranscribeFn = func(_ context.Context, _ voice.Tools, _, _ string) (string, error) {
		return transcript, nil
	}
	t.Cleanup(func() {
		listenFindFunc, listenRecordFunc, listenTranscribeFn = oldFind, oldRec, oldTr
	})
	return paths
}

// fakeInterrupts swaps in a Ctrl-C source driven by ch.
func fakeInterrupts(t *testing.T, ch chan os.Signal) {
	t.Helper()
	old := listenWatchSignals
	listenWatchSignals = func() listenSignalWatcher {
		return listenSignalWatcher{Ch: ch, Stop: func() {}}
	}
	t.Cleanup(func() { listenWatchSignals = old })
}

func TestListenCmdPrintsTranscriptAndDeletesTheRecording(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	paths := mockListenVoice(t, "hello world")

	var out, errs strings.Builder
	listenCmd.SetOut(&out)
	listenCmd.SetErr(&errs)

	if err := runListen(listenCmd, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hello world\n" {
		t.Errorf("stdout = %q, want %q", out.String(), "hello world\n")
	}
	if want := "Recording for up to 15 s, press Ctrl-C to stop early.\n"; !strings.Contains(errs.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", errs.String(), want)
	}
	if len(*paths) != 1 {
		t.Fatalf("recorder called %d times, want 1", len(*paths))
	}
	if _, err := os.Stat((*paths)[0]); !os.IsNotExist(err) {
		t.Errorf("temporary recording %s must be deleted", (*paths)[0])
	}
}

func TestListenCmdTranscribesAnExistingFile(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	paths := mockListenVoice(t, "from file")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	listenFile = "clip.wav"

	var out strings.Builder
	listenCmd.SetOut(&out)

	if err := runListen(listenCmd, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "from file\n" {
		t.Errorf("stdout = %q, want %q", out.String(), "from file\n")
	}
	if len(*paths) != 0 {
		t.Errorf("--file must not record, recorder called %d times", len(*paths))
	}
	if _, err := os.Stat("clip.wav"); err != nil {
		t.Errorf("--file must not delete the input file: %v", err)
	}
}

func TestListenCmdAskSendsAfterConfirmation(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("ANSWER-TEXT"))
	resetListen(t)
	mockListenVoice(t, "what is the capital of France")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	listenFile, listenAsk = "clip.wav", true
	listenStdin = strings.NewReader("y\n")

	var out, errs strings.Builder
	listenCmd.SetOut(&out)
	listenCmd.SetErr(&errs)

	oldStdout := os.Stdout
	os.Stdout = discardPipe(t)
	err := runListen(listenCmd, nil)
	os.Stdout = oldStdout

	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "what is the capital of France\n" {
		t.Errorf("the text must be shown first: %q", out.String())
	}
	if !strings.Contains(errs.String(), "Send this? [Y/n] ") {
		t.Errorf("confirmation prompt missing: %q", errs.String())
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "what is the capital of France") {
		t.Errorf("expected one chat request with the text, got %d: %v", len(*bodies), *bodies)
	}
}

func TestListenCmdAskDeclinedIsNotSent(t *testing.T) {
	for _, reply := range []string{"n\n", "no\n"} {
		t.Run(reply, func(t *testing.T) {
			bodies, _ := agentSandbox(t)
			resetListen(t)
			mockListenVoice(t, "secret question")
			put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
			listenFile, listenAsk = "clip.wav", true
			listenStdin = strings.NewReader(reply)

			var out strings.Builder
			listenCmd.SetOut(&out)
			if err := runListen(listenCmd, nil); err != nil {
				t.Fatal(err)
			}
			if out.String() != "secret question\n" {
				t.Errorf("the text must still be shown: %q", out.String())
			}
			if len(*bodies) != 0 {
				t.Errorf("a declined send must not reach the model, got %d requests", len(*bodies))
			}
		})
	}
}

func TestListenCmdYesSkipsThePrompt(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("ANSWER-TEXT"))
	resetListen(t)
	mockListenVoice(t, "quick question")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	listenFile, listenAsk, listenYes = "clip.wav", true, true

	var errs strings.Builder
	listenCmd.SetErr(&errs)

	oldStdout := os.Stdout
	os.Stdout = discardPipe(t)
	err := runListen(listenCmd, nil)
	os.Stdout = oldStdout

	if err != nil {
		t.Fatal(err)
	}
	if errs.String() != "" {
		t.Errorf("--yes must skip the prompt, got %q", errs.String())
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "quick question") {
		t.Errorf("expected the text to be sent, got %d requests: %v", len(*bodies), *bodies)
	}
}

func TestListenCmdAgentSendsAfterConfirmation(t *testing.T) {
	bodies, _ := agentSandbox(t, toolCall("list_dir", `{"path":"."}`), answer("DONE"))
	resetListen(t)
	mockListenVoice(t, "fix the failing test")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	listenFile, listenAgent = "clip.wav", true
	listenStdin = strings.NewReader("y\n")

	var out, errs strings.Builder
	listenCmd.SetOut(&out)
	listenCmd.SetErr(&errs)

	oldStdout := os.Stdout
	os.Stdout = discardPipe(t)
	err := runListen(listenCmd, nil)
	os.Stdout = oldStdout

	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "fix the failing test\n" {
		t.Errorf("the text must be shown first: %q", out.String())
	}
	if !strings.Contains(errs.String(), "Send this? [Y/n] ") {
		t.Errorf("confirmation prompt missing: %q", errs.String())
	}
	if len(*bodies) == 0 || !strings.Contains((*bodies)[0], "fix the failing test") {
		t.Errorf("expected the agent to receive the task, got %d requests: %v", len(*bodies), *bodies)
	}
}

func TestListenCmdAgentDeclinedIsNotSent(t *testing.T) {
	bodies, _ := agentSandbox(t)
	resetListen(t)
	mockListenVoice(t, "dangerous task")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	listenFile, listenAgent = "clip.wav", true
	listenStdin = strings.NewReader("n\n")

	var errs strings.Builder
	listenCmd.SetErr(&errs)

	if err := runListen(listenCmd, nil); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 0 {
		t.Errorf("a declined send must not reach the agent, got %d requests", len(*bodies))
	}
}

func TestListenCmdRefusesAskAndAgentTogether(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	mockListenVoice(t, "either way")
	listenAsk, listenAgent = true, true

	err := runListen(listenCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--ask and --agent cannot be combined") {
		t.Errorf("err = %v, want the combination refused", err)
	}
}

func TestListenCmdMissingToolsErrorIsVerbatim(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	want := errors.New("voice setup incomplete:\n  - whisper-cli not found on PATH: build or install it from the whisper.cpp project (https://github.com/ggml-org/whisper.cpp)")
	oldFind := listenFindFunc
	listenFindFunc = func(string) (voice.Tools, error) { return voice.Tools{}, want }
	t.Cleanup(func() { listenFindFunc = oldFind })

	err := runListen(listenCmd, nil)
	if err != want {
		t.Errorf("err = %v, want voice.Find's error passed through as is", err)
	}
}

func TestListenCmdFirstInterruptStopsRecordingOnly(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	ch := make(chan os.Signal, 2)
	fakeInterrupts(t, ch)
	paths := mockListenVoice(t, "partial words", func(ctx context.Context, wav string) error {
		<-ctx.Done()
		return os.WriteFile(wav, make([]byte, 100), 0o600)
	})

	var out, errs strings.Builder
	listenCmd.SetOut(&out)
	listenCmd.SetErr(&errs)

	done := make(chan error, 1)
	go func() { done <- runListen(listenCmd, nil) }()
	ch <- os.Interrupt

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first Ctrl-C must stop the recording and continue")
	}
	if out.String() != "partial words\n" {
		t.Errorf("stdout = %q, want the partial recording transcribed", out.String())
	}
	if len(*paths) != 1 {
		t.Fatalf("recorder called %d times, want 1", len(*paths))
	}
	if _, err := os.Stat((*paths)[0]); !os.IsNotExist(err) {
		t.Errorf("temporary recording %s must be deleted", (*paths)[0])
	}
}

func TestListenCmdSecondInterruptExits(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	ch := make(chan os.Signal, 2)
	fakeInterrupts(t, ch)
	mockListenVoice(t, "irrelevant", func(ctx context.Context, wav string) error {
		<-ctx.Done()
		return os.WriteFile(wav, make([]byte, 100), 0o600)
	})

	exited := make(chan int, 1)
	oldExit := listenExit
	listenExit = func(code int) { exited <- code }
	t.Cleanup(func() { listenExit = oldExit })

	var errs strings.Builder
	listenCmd.SetErr(&errs)

	done := make(chan struct{})
	go func() {
		_, _ = recordForListen(listenCmd, listenFakeTools())
		close(done)
	}()
	ch <- os.Interrupt
	ch <- os.Interrupt

	select {
	case code := <-exited:
		if code != 130 {
			t.Errorf("exit code = %d, want 130", code)
		}
		if len(exited) != 0 {
			t.Error("exit called more than once")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second Ctrl-C must exit the command")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("recording did not finish after the first interrupt")
	}
}

func TestListenCmdNoAudioWhenStoppedTooEarly(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	ch := make(chan os.Signal, 2)
	fakeInterrupts(t, ch)
	paths := mockListenVoice(t, "never heard", func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	})

	var errs strings.Builder
	listenCmd.SetErr(&errs)

	done := make(chan error, 1)
	go func() { done <- runListen(listenCmd, nil) }()
	ch <- os.Interrupt

	select {
	case err := <-done:
		if err == nil || err.Error() != "no audio was recorded" {
			t.Errorf("err = %v, want no audio was recorded", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runListen did not return")
	}
	if len(*paths) != 1 {
		t.Fatalf("recorder called %d times, want 1", len(*paths))
	}
	if _, err := os.Stat((*paths)[0]); !os.IsNotExist(err) {
		t.Errorf("empty recording %s must be deleted", (*paths)[0])
	}
}

func TestListenCmdLeavesConfigAlone(t *testing.T) {
	agentSandbox(t)
	resetListen(t)
	mockListenVoice(t, "hi there")
	before := *cfg

	var out strings.Builder
	listenCmd.SetOut(&out)
	if err := runListen(listenCmd, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*cfg, before) {
		t.Errorf("config changed:\n before: %+v\n after:  %+v", before, *cfg)
	}
}

func TestListenCmdConfirmParsing(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"\n", true},
		{"y\n", true},
		{"YES\n", true},
		{"sure\n", true},
		{"n\n", false},
		{"No \n", false},
		{"y", true},
	}
	for _, c := range cases {
		listenStdin = strings.NewReader(c.in)
		var p strings.Builder
		got, err := confirmSend(&p)
		if err != nil {
			t.Fatalf("confirmSend(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("confirmSend(%q) = %v, want %v", c.in, got, c.want)
		}
		if p.String() != "Send this? [Y/n] " {
			t.Errorf("prompt = %q, want %q", p.String(), "Send this? [Y/n] ")
		}
	}
	listenStdin = nil
}

func TestListenCmdNoAnswerIsNotSent(t *testing.T) {
	listenStdin = strings.NewReader("")
	defer func() { listenStdin = nil }()
	if send, err := confirmSend(io.Discard); err != nil || send {
		t.Errorf("confirmSend without an answer = %v, %v; want false", send, err)
	}
}

func TestListenCmdHelpMarksExperimental(t *testing.T) {
	if !strings.Contains(listenCmd.Short, "experimental") {
		t.Errorf("Short = %q, must mark the command experimental", listenCmd.Short)
	}
	if !strings.Contains(listenCmd.Long, "Experimental") {
		t.Errorf("Long = %q, must mark the command experimental", listenCmd.Long)
	}
}
