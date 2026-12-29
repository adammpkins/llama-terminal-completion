package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/dataset"
	"github.com/spf13/cobra"
)

// Flag values of `lt export lora`, package-level so tests can set and reset
// them.
var (
	exportOutput     string
	exportForce      bool
	exportKeepTools  bool
	exportDryRun     bool
	exportSessionSel []string
)

var exportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export saved conversations for model training",
}

var exportLoraCmd = &cobra.Command{
	Use:   "lora",
	Short: "Collect sessions and chat history into a LoRA training file",
	Long: `Collects every saved session and chat conversation into one JSONL file in
the OpenAI chat format, one example per user turn that ended well. User text
is reduced to what you typed, and common secrets are replaced with
[redacted].

The file is written with mode 0600, to a temporary file first, and never
overwritten without --force. Use -o - to write to stdout instead.

Examples:
  lt export lora
  lt export lora -o my-data.jsonl --force
  lt export lora --session debugging --dry-run
  lt export lora -o - | less`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runExport(cmd)
	},
}

func init() {
	f := exportLoraCmd.Flags()
	f.StringVarP(&exportOutput, "output", "o", "lt-dataset.jsonl", "output file (- writes to stdout)")
	f.BoolVar(&exportForce, "force", false, "overwrite the output file if it exists")
	f.BoolVar(&exportKeepTools, "keep-tools", false, "keep tool calls and their results in the examples")
	f.BoolVar(&exportDryRun, "dry-run", false, "only count what would be exported")
	f.StringSliceVar(&exportSessionSel, "session", nil, "export only this session, repeatable")
	exportCmd.AddCommand(exportLoraCmd)
	rootCmd.AddCommand(exportCmd)
}

// runExport collects the selected sources, exports them and prints the
// report on stderr.
func runExport(cmd *cobra.Command) error {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	convs, err := collectExportSources(exportSessionSel, errOut)
	if err != nil {
		return err
	}
	if len(convs) == 0 {
		return fmt.Errorf("nothing to export: sessions come from lt ask --session <name> and lt agent --session <name>, chat conversations are saved automatically by lt chat")
	}

	opts := dataset.Options{KeepTools: exportKeepTools, Strip: visibleText}
	var rep dataset.Report
	switch {
	case exportDryRun:
		rep, err = dataset.Export(io.Discard, convs, opts)
	case exportOutput == "-":
		rep, err = dataset.Export(out, convs, opts)
	default:
		rep, err = writeDatasetFile(exportOutput, convs, opts, exportForce)
	}
	if err != nil {
		return err
	}
	printExportSummary(errOut, rep, exportDryRun)
	return nil
}

// collectExportSources gathers the conversations for an export. With names,
// exactly those sessions, in the order given (repeats ignored); otherwise
// every saved session, sorted by file name, followed by every saved chat
// conversation. A session file that cannot be read or parsed is reported on
// errOut and skipped.
func collectExportSources(names []string, errOut io.Writer) ([][]client.ChatMessage, error) {
	if len(names) > 0 {
		convs := make([][]client.ChatMessage, 0, len(names))
		seen := make(map[string]bool, len(names))
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			s, err := loadSessionFull(name)
			if err != nil {
				return nil, err
			}
			if s == nil {
				return nil, fmt.Errorf("unknown session %q", name)
			}
			convs = append(convs, s.Messages)
		}
		return convs, nil
	}

	dir := getSessionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		entries = nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	convs := make([][]client.ChatMessage, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			_, _ = fmt.Fprintf(errOut, "skipping unreadable session %s: %v\n", e.Name(), err)
			continue
		}
		var s Session
		if err := json.Unmarshal(data, &s); err != nil {
			_, _ = fmt.Fprintf(errOut, "skipping unreadable session %s: %v\n", e.Name(), err)
			continue
		}
		convs = append(convs, s.Messages)
	}

	chats, err := listConversations()
	if err != nil {
		return nil, err
	}
	for i := range chats {
		convs = append(convs, chats[i].Messages)
	}
	return convs, nil
}

// writeDatasetFile exports the conversations to path: a temporary file in the
// same folder is written and renamed into place, so a failure leaves no half
// file behind. An existing file is refused unless force is set. The finished
// file has mode 0600.
func writeDatasetFile(path string, convs [][]client.ChatMessage, o dataset.Options, force bool) (dataset.Report, error) {
	if _, err := os.Stat(path); err == nil {
		if !force {
			return dataset.Report{}, fmt.Errorf("%s already exists, use --force to overwrite it", path)
		}
	} else if !os.IsNotExist(err) {
		return dataset.Report{}, err
	}

	f, err := os.CreateTemp(filepath.Dir(path), ".lt-export-*.tmp")
	if err != nil {
		return dataset.Report{}, err
	}
	tmp := f.Name()
	defer func() {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
	}()

	rep, err := dataset.Export(f, convs, o)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return rep, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return rep, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return rep, err
	}
	tmp = ""
	return rep, nil
}

// printExportSummary writes every number of the report in plain words to w,
// ending with the redaction warning.
func printExportSummary(w io.Writer, rep dataset.Report, dryRun bool) {
	examples := "examples written"
	if dryRun {
		examples = "examples to write"
	}
	_, _ = fmt.Fprintf(w, "conversations scanned: %d\n", rep.Conversations)
	_, _ = fmt.Fprintf(w, "%s: %d\n", examples, rep.Examples)
	_, _ = fmt.Fprintf(w, "turns skipped, answer too short or tool result missing: %d\n", rep.SkippedShort)
	_, _ = fmt.Fprintf(w, "turns skipped, tool call declined or blocked: %d\n", rep.SkippedDeclined)
	_, _ = fmt.Fprintf(w, "examples skipped, too large: %d\n", rep.SkippedLarge)
	_, _ = fmt.Fprintf(w, "duplicate examples dropped: %d\n", rep.Duplicates)
	_, _ = fmt.Fprintf(w, "secrets redacted: %d\n", rep.Redactions)
	_, _ = fmt.Fprintln(w, "Read the file before training: redaction finds common secrets, not every one.")
}
