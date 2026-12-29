package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/doctor"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// doctorJSON selects the --json output of lt doctor.
var doctorJSON bool

// userConfigDir resolves the OS user configuration directory; tests replace
// it to point at a temporary folder.
var userConfigDir = os.UserConfigDir

// doctorCmd checks that LlamaTerm's configuration and model server are
// usable. A broken config file is reported by the config check instead of
// stopping the run.
var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check that your configuration and model server are usable",
	Long: `Run the checks LlamaTerm needs before an agent run: config file,
state folder, server endpoint, model, chat, tool calls, context window and
git. Each check prints one line as it finishes. A broken config file is
reported by the config check instead of stopping the run.

With --json the results are printed as a single JSON array.

Examples:
  lt doctor
  lt doctor --json`,
	Args:              cobra.NoArgs,
	RunE:              runDoctor,
	PersistentPreRunE: doctorPreRun,
	SilenceUsage:      true,
}

func init() {
	doctorCmd.Flags().BoolVar(&doctorJSON, "json", false, "Print the results as a JSON array")
	rootCmd.AddCommand(doctorCmd)
}

// doctorPreRun loads the config for lt doctor. Unlike the root command's
// pre-run it keeps going when the config file is broken: the run falls back
// to the defaults and the config check reports the problem.
func doctorPreRun(_ *cobra.Command, _ []string) error {
	c, err := config.Load()
	if err != nil {
		c = config.DefaultConfig()
	}
	cfg = c
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	if apiKey != "" {
		cfg.APIKey = apiKey
	}
	if model != "" {
		cfg.Model = model
	}
	return nil
}

// runDoctor runs every check, printing each result as it arrives, and fails
// with "N of M checks failed" when any check failed.
func runDoctor(cmd *cobra.Command, _ []string) error {
	w := cmd.OutOrStdout()

	stateDir, err := userConfigDir()
	if err != nil {
		return fmt.Errorf("cannot find the user config directory: %w", err)
	}
	in := doctor.Input{
		BaseURL:       cfg.BaseURL,
		APIKey:        cfg.APIKey,
		Model:         cfg.Model,
		ContextWindow: cfg.ContextWindow,
		ConfigPath:    viper.ConfigFileUsed(),
		StateDir:      filepath.Join(stateDir, "lt"),
	}
	if in.ConfigPath == "" {
		in.ConfigPath = config.GetConfigPath()
	}

	if !doctorJSON {
		_, _ = fmt.Fprintf(w, "checking %s (model %s)\n", in.BaseURL, in.Model)
	}

	results := doctor.Run(cmd.Context(), in, func(r doctor.Result) {
		if doctorJSON {
			return
		}
		doctor.Render(w, []doctor.Result{r})
	})

	code := doctor.ExitCode(results)
	if doctorJSON {
		b, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w, string(b))
	} else if code == 0 {
		_, _ = fmt.Fprintln(w, `Ready. Try: lt agent "what does this project do?"`)
	}
	if code != 0 {
		failed := 0
		for _, r := range results {
			if r.Status == doctor.StatusFail {
				failed++
			}
		}
		return fmt.Errorf("%d of %d checks failed", failed, len(results))
	}
	return nil
}
