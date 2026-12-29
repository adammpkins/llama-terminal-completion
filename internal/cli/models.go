package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

// modelsRow is one line of `lt models list`: the declared target plus its
// saved probe result, if any. It never carries an API key.
type modelsRow struct {
	Name          string          `json:"name"`
	Model         string          `json:"model"`
	BaseURL       string          `json:"base_url"`
	GPU           string          `json:"gpu"`
	VRAMGB        float64         `json:"vram_gb"`
	MaxParallel   int             `json:"max_parallel"`
	ContextWindow int             `json:"context_window"`
	GoodFor       string          `json:"good_for"`
	Profile       *models.Profile `json:"profile"`
}

var (
	modelsJSON bool
	probeTries int
)

// probeContext builds the cancellable context of a probe run. Production stops
// it on Ctrl-C; tests replace it.
var probeContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// modelsCmd lists and probes the models work can be pinned to. Running it
// bare behaves like `lt models list`.
var modelsCmd = &cobra.Command{
	Use:   "models",
	Short: "List and probe the models you can pin work to",
	Long: `Shows every model declared in config.yaml next to what probing measured:
tool reliability, vision, speed and context window.

Examples:
  lt models             # List models and their measured stats
  lt models probe       # Measure every model
  lt models probe fast  # Measure one model`,
	RunE: runModelsList,
}

// modelsListCmd prints the table of declared models and saved probe results.
var modelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List models and their measured stats",
	RunE:  runModelsList,
}

// modelsProbeCmd measures the named models (all of them without names), one
// after the other, saving each profile as soon as it is done.
var modelsProbeCmd = &cobra.Command{
	Use:   "probe [name...]",
	Short: "Measure speed, tool use, vision and context of models",
	RunE:  runModelsProbe,
}

func init() {
	modelsCmd.Flags().BoolVar(&modelsJSON, "json", false, "Output raw JSON instead of text")
	modelsListCmd.Flags().BoolVar(&modelsJSON, "json", false, "Output raw JSON instead of text")
	modelsProbeCmd.Flags().IntVar(&probeTries, "tries", 5, "Tool-call attempts per model (1-20)")
	modelsCmd.AddCommand(modelsListCmd, modelsProbeCmd)
	rootCmd.AddCommand(modelsCmd)
}

// runModelsList prints the registry (default first) filled with the saved
// probe results, as a table or as JSON with --json.
func runModelsList(cmd *cobra.Command, _ []string) error {
	reg, err := models.New(cfg, os.Getenv)
	if err != nil {
		return err
	}
	path, err := models.ProfilesPath()
	if err != nil {
		return err
	}
	profiles, err := models.LoadProfiles(path)
	if err != nil {
		return err
	}

	targets := reg.List()
	rows := make([]modelsRow, 0, len(targets))
	for _, t := range targets {
		p, ok := profiles[models.ProfileKey(t.BaseURL, t.Model)]
		var pp *models.Profile
		if ok {
			pp = &p
		}
		rows = append(rows, rowFromTarget(t, pp))
	}

	out := cmd.OutOrStdout()
	if modelsJSON {
		data, merr := json.MarshalIndent(rows, "", "  ")
		if merr != nil {
			return merr
		}
		_, _ = fmt.Fprintln(out, string(data))
		return nil
	}
	renderModelsTable(out, rows)
	return nil
}

// runModelsProbe measures the given models (all of them without names), one
// after the other, because measuring in parallel would falsify the speeds.
// Each profile is saved right after its model; a model that did not answer at
// all is left unsaved and makes the command fail.
func runModelsProbe(cmd *cobra.Command, args []string) error {
	if probeTries < 1 || probeTries > 20 {
		return fmt.Errorf("--tries must be between 1 and 20")
	}
	reg, err := models.New(cfg, os.Getenv)
	if err != nil {
		return err
	}
	targets := reg.List()
	if len(args) > 0 {
		targets = make([]models.Target, 0, len(args))
		for _, name := range args {
			t, err := reg.Get(name)
			if err != nil {
				return err // unknown names fail before anything is probed
			}
			targets = append(targets, t)
		}
	}
	path, err := models.ProfilesPath()
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	ctx, cancel := probeContext()
	defer cancel()

	mainURL := reg.Default().BaseURL
	var failed []string
	for _, t := range targets {
		_, _ = fmt.Fprintf(out, "Probing %s (%s)...\n", t.Name, t.Model)
		p := models.Probe(ctx, t, models.ProbeOptions{
			ToolTries: probeTries,
			Progress:  func(step string) { _, _ = fmt.Fprintln(errOut, step) },
		})
		writeModelRows(out, []modelsRow{rowFromTarget(t, &p)}, mainURL)
		for _, line := range p.Errors {
			_, _ = fmt.Fprintln(errOut, line)
		}
		if ctx.Err() != nil {
			// An interrupted probe is not saved, so an older good profile survives.
			return fmt.Errorf("probe interrupted while probing %s", t.Name)
		}
		if p.ToolTries == 0 && p.TokensPerSecond == 0 {
			failed = append(failed, t.Name)
			continue
		}
		if err := models.SaveProfile(path, p); err != nil {
			return err
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("these models did not answer any request: %s", strings.Join(failed, ", "))
	}
	return nil
}

// rowFromTarget turns a target and a profile (nil when unmeasured) into a
// table row.
func rowFromTarget(t models.Target, p *models.Profile) modelsRow {
	return modelsRow{
		Name:          t.Name,
		Model:         t.Model,
		BaseURL:       t.BaseURL,
		GPU:           t.GPU,
		VRAMGB:        t.VRAMGB,
		MaxParallel:   t.MaxParallel,
		ContextWindow: t.ContextWindow,
		GoodFor:       t.GoodFor,
		Profile:       p,
	}
}

// renderModelsTable writes the aligned table of rows to w, then a hint to run
// the probe when something is still unmeasured, and a config example when no
// extra models are declared.
func renderModelsTable(w io.Writer, rows []modelsRow) {
	writeModelRows(w, rows, rows[0].BaseURL)

	unmeasured := false
	for _, r := range rows {
		if rowUnmeasured(r.Profile) {
			unmeasured = true
			break
		}
	}
	if unmeasured {
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, "Run `lt models probe` to measure them.")
	}
	if len(rows) == 1 {
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, "No extra models are declared. Add some to config.yaml:")
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprint(w, `models:
  - name: fast
    model: qwen2.5:7b-instruct
    gpu: card1
    vram_gb: 8
    max_parallel: 2
gpus:
  - id: card1
    vram_gb: 8
`)
	}
}

// writeModelRows writes the aligned table of rows, header included, to w. The
// server column appears only when at least one row uses another server than
// mainURL, which shows there as "-".
func writeModelRows(w io.Writer, rows []modelsRow, mainURL string) {
	showServer := false
	for _, r := range rows {
		if r.BaseURL != mainURL {
			showServer = true
			break
		}
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	header := "name\tmodel\tgpu\tvram\tparallel\ttools\tvision\tspeed\tcontext"
	if showServer {
		header += "\tserver"
	}
	_, _ = fmt.Fprintln(tw, header)
	for _, r := range rows {
		_, _ = fmt.Fprintln(tw, strings.Join(modelRowCells(r, mainURL, showServer), "\t"))
	}
	_ = tw.Flush()
}

// modelRowCells formats one row of the models table; what was not measured is
// "-".
func modelRowCells(r modelsRow, mainURL string, showServer bool) []string {
	cells := []string{
		r.Name,
		r.Model,
		dashIfEmpty(r.GPU),
		vramCell(r.VRAMGB),
		strconv.Itoa(r.MaxParallel),
		toolsCell(r.Profile),
		visionCell(r.Profile),
		speedCell(r.Profile),
		contextCell(r.Profile, r.ContextWindow),
	}
	if showServer {
		server := "-"
		if r.BaseURL != mainURL {
			server = r.BaseURL
		}
		cells = append(cells, server)
	}
	return cells
}

// rowUnmeasured reports whether probing could still fill this row in: tools,
// vision, speed or context missing. Config-only columns such as GPU and VRAM
// do not count, because the probe cannot measure them.
func rowUnmeasured(p *models.Profile) bool {
	return p == nil || p.ToolTries == 0 || p.Vision == nil || p.TokensPerSecond <= 0 || p.ContextWindow <= 0
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// vramCell renders VRAMGB as "7 GB"; 0 was not declared.
func vramCell(v float64) string {
	if v <= 0 {
		return "-"
	}
	return strconv.FormatFloat(v, 'f', -1, 64) + " GB"
}

// toolsCell renders ToolOK out of ToolTries, e.g. "5/5".
func toolsCell(p *models.Profile) string {
	if p == nil || p.ToolTries == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d", p.ToolOK, p.ToolTries)
}

// visionCell renders the measured vision flag; nil was not measured.
func visionCell(p *models.Profile) string {
	if p == nil || p.Vision == nil {
		return "-"
	}
	if *p.Vision {
		return "yes"
	}
	return "no"
}

// speedCell renders tokens per second, e.g. "96 tok/s".
func speedCell(p *models.Profile) string {
	if p == nil || p.TokensPerSecond <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f tok/s", p.TokensPerSecond)
}

// contextCell prefers the measured window over the declared one.
func contextCell(p *models.Profile, declared int) string {
	if p != nil && p.ContextWindow > 0 {
		return strconv.Itoa(p.ContextWindow)
	}
	if declared > 0 {
		return strconv.Itoa(declared)
	}
	return "-"
}
