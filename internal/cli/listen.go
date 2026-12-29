package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/voice"
	"github.com/spf13/cobra"
)

// wavHeaderBytes is the size of a bare RIFF/WAV header; a recording no larger
// than this holds no audio.
const wavHeaderBytes = 44

var (
	listenSeconds   int
	listenFile      string
	listenAsk       bool
	listenAgent     bool
	listenYes       bool
	listenModelFile string
	listenLanguage  string
	listenDevice    string
)

// listenStdin supplies the answer to the "Send this?" prompt; nil means the
// real stdin.
var listenStdin io.Reader = nil

// Overridable in tests.
var (
	listenFindFunc     = voice.Find
	listenRecordFunc   = voice.Record
	listenTranscribeFn = voice.Transcribe
	listenCreateTemp   = os.CreateTemp
	listenExit         = os.Exit
)

// listenSignalWatcher bundles the Ctrl-C channel with its cleanup.
type listenSignalWatcher struct {
	Ch   <-chan os.Signal
	Stop func()
}

// listenWatchSignals watches for Ctrl-C during recording; tests replace it
// with a fake channel.
var listenWatchSignals = func() listenSignalWatcher {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	return listenSignalWatcher{Ch: ch, Stop: func() { signal.Stop(ch) }}
}

var listenCmd = &cobra.Command{
	Use:   "listen",
	Short: "Speak instead of typing (experimental)",
	Long: `Experimental: speak instead of typing.

Records microphone audio (up to --seconds, press Ctrl-C to stop early),
transcribes it with the local whisper-cli (whisper.cpp), and prints the text
on stdout. Nothing is downloaded and nothing leaves the machine.

Needs a recorder (ffmpeg, sox or arecord) and whisper-cli with a ggml model
file, taken from --model-file or the LT_WHISPER_MODEL environment variable.

Examples:
  lt listen                     # record 15 s and print the transcript
  lt listen --seconds 30        # record up to 30 s
  lt listen --file x.wav        # transcribe an existing recording
  lt listen --ask               # ask the model about what you said
  lt listen --agent             # hand what you said to the agent as a task
  lt listen --yes --agent       # send without confirming`,
	Args: cobra.NoArgs,
	RunE: runListen,
}

func init() {
	listenCmd.Flags().IntVar(&listenSeconds, "seconds", 15, "Maximum seconds to record")
	listenCmd.Flags().StringVar(&listenFile, "file", "", "Transcribe an existing WAV file instead of recording")
	listenCmd.Flags().BoolVar(&listenAsk, "ask", false, "Send the transcript as a question to the model")
	listenCmd.Flags().BoolVar(&listenAgent, "agent", false, "Send the transcript as a task to the agent")
	listenCmd.Flags().BoolVarP(&listenYes, "yes", "y", false, "Skip the \"send this?\" confirmation")
	listenCmd.Flags().StringVar(&listenModelFile, "model-file", "", "Whisper ggml model file (default: $LT_WHISPER_MODEL)")
	listenCmd.Flags().StringVar(&listenLanguage, "language", "", "Transcript language (default: auto-detect)")
	listenCmd.Flags().StringVar(&listenDevice, "device", "", "Microphone device name (required for ffmpeg on windows)")
	rootCmd.AddCommand(listenCmd)
}

// runListen finds the voice tools, records (or takes --file), transcribes,
// prints the text and, with --ask or --agent, sends it to the model or the
// agent after a "Send this? [Y/n]" confirmation (--yes skips it).
func runListen(cmd *cobra.Command, args []string) error {
	if listenAsk && listenAgent {
		return fmt.Errorf("--ask and --agent cannot be combined")
	}

	tools, err := listenFindFunc(listenModelFile)
	if err != nil {
		return err
	}

	wav := listenFile
	created := false
	if wav == "" {
		wav, err = recordForListen(cmd, tools)
		if err != nil {
			return err
		}
		created = true
	}
	if created {
		defer func() { _ = os.Remove(wav) }()
	}

	text, err := listenTranscribeFn(context.Background(), tools, wav, listenLanguage)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), text)

	if !listenAsk && !listenAgent {
		return nil
	}

	send := listenYes
	if !send {
		send, err = confirmSend(cmd.ErrOrStderr())
		if err != nil {
			return err
		}
	}
	if !send {
		return nil
	}
	if listenAsk {
		return askModel("", text) // spoken, not typed: "@" names no files
	}
	return runAgentTask(text, text)
}

// confirmSend prints "Send this? [Y/n] " to out and reads the answer from
// listenStdin (or the real stdin). Enter counts as yes; no answer at all, as
// without a terminal, counts as no.
func confirmSend(out io.Writer) (bool, error) {
	in := listenStdin
	if in == nil {
		in = os.Stdin
	}
	_, _ = fmt.Fprint(out, "Send this? [Y/n] ")
	response, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return false, err
	}
	if response == "" {
		_, _ = fmt.Fprintln(out)
		return false, nil
	}
	switch strings.TrimSpace(strings.ToLower(response)) {
	case "n", "no":
		return false, nil
	default:
		return true, nil
	}
}

// recordForListen records up to listenSeconds of microphone audio into a new
// temporary WAV file and returns its path, which the caller removes. The
// first Ctrl-C stops the recording early and keeps what was captured; a
// second one exits the process.
func recordForListen(cmd *cobra.Command, tools voice.Tools) (string, error) {
	f, err := listenCreateTemp("", "lt-listen-*.wav")
	if err != nil {
		return "", err
	}
	wav := f.Name()
	_ = f.Close()

	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Recording for up to %d s, press Ctrl-C to stop early.\n", listenSeconds)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watcher := listenWatchSignals()
	defer watcher.Stop()
	go func() {
		interrupts := 0
		for range watcher.Ch {
			interrupts++
			if interrupts == 1 {
				cancel()
			} else {
				_ = os.Remove(wav)
				listenExit(130)
			}
		}
	}()

	recDone := make(chan error, 1)
	go func() { recDone <- listenRecordFunc(ctx, tools, listenDevice, wav, listenSeconds) }()
	rerr := <-recDone

	info, serr := os.Stat(wav)
	if serr != nil || info.Size() <= wavHeaderBytes {
		_ = os.Remove(wav)
		if rerr != nil && !errors.Is(rerr, context.Canceled) {
			return "", rerr
		}
		return "", fmt.Errorf("no audio was recorded")
	}
	return wav, nil
}
