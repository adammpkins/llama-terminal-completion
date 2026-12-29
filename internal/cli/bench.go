//go:build bench

// Package cli: bench subcommand.
//
// This file is only compiled when the "bench" build tag is set:
//
//	go build -tags bench ./...
//
// It wires the internal/bench harness to the lt CLI as `lt bench run`,
// keeping the core pipeline (go build/vet/test/lint in the gate) blind to
// the experimental command.
package cli

import (
	"context"
	"fmt"

	"github.com/adammpkins/llama-terminal-completion/internal/bench"
	"github.com/spf13/cobra"
)

var (
	benchEndpoint  string
	benchModel     string
	benchMaxIter   int
	benchRounds    int
	benchAllowExec bool
	benchScenario  []string
)

var benchCmd = &cobra.Command{
	Use:   "bench",
	Short: "Reliability benchmark harness (experimental; build with -tags bench)",
	Long: `Run reliability scenarios against a live model endpoint to grade its
tool-calling behaviour (malformed JSON, unknown tools, truncation, false
calls, non-convergence) and real tasks it must complete end to end. The
scenarios run for real; by default the model may not run shell commands.
Pass --allow-exec to let it (they run on this machine, in a temporary
folder).

--endpoint and --model default to the values in your config file.

This command is experimental and only available when built with the "bench" tag:
  go build -tags bench -o bin/lt ./cmd/lt
  lt bench run --endpoint http://localhost:1234/v1 --model llama-3.2`,
}

var benchRunCmd = &cobra.Command{
	Use:   "run [scenarios...]",
	Short: "Run reliability scenarios against an endpoint",
	RunE:  runBench,
}

func init() {
	benchRunCmd.Flags().StringVar(&benchEndpoint, "endpoint", "", "API endpoint URL (default: value from config)")
	benchRunCmd.Flags().StringVarP(&benchModel, "model", "m", "", "Model name to use (default: value from config)")
	benchRunCmd.Flags().IntVar(&benchMaxIter, "max-iterations", 0, "Max agent iterations per scenario (0 = default)")
	benchRunCmd.Flags().IntVar(&benchRounds, "rounds", 1, "Run every scenario this many times (default 1)")
	benchRunCmd.Flags().BoolVar(&benchAllowExec, "allow-exec", false, "Let the model run shell commands (they run on this machine, in a temporary folder)")
	benchRunCmd.Flags().StringSliceVar(&benchScenario, "scenario", nil, "Run only named scenarios (default: all standard scenarios)")

	benchCmd.AddCommand(benchRunCmd)
	rootCmd.AddCommand(benchCmd)
}

func runBench(cmd *cobra.Command, args []string) error {
	// If scenario names are passed as positional args, use those; otherwise
	// honoured --scenario flag; otherwise all standard scenarios.
	names := benchScenario
	if len(args) > 0 {
		names = args
	}

	// Live scenarios are the standard ones without their scripted responses
	// and with expectations that grade a well-behaved model, followed by the
	// real tasks a model must complete.
	all := append(bench.LiveScenarios(), bench.TaskScenarios()...)

	var scenarios []bench.Scenario
	if len(names) == 0 {
		scenarios = all
	} else {
		byName := make(map[string]bench.Scenario, len(all))
		for _, s := range all {
			byName[s.Name] = s
		}
		for _, n := range names {
			s, ok := byName[n]
			if !ok {
				return fmt.Errorf("unknown scenario %q", n)
			}
			scenarios = append(scenarios, s)
		}
	}

	// Endpoint and model fall back to the values in the loaded config (the
	// package-level cfg set by PersistentPreRunE).
	endpoint := benchEndpoint
	if endpoint == "" {
		endpoint = cfg.BaseURL
	}
	model := benchModel
	if model == "" {
		model = cfg.Model
	}

	// The configured key belongs to the configured endpoint; never send it to
	// another host given with --endpoint.
	apiKey := ""
	if endpoint == cfg.BaseURL {
		apiKey = cfg.APIKey
	}

	runCfg := bench.RunnerConfig{
		Endpoint:      endpoint,
		Model:         model,
		MaxIterations: benchMaxIter,
		APIKey:        apiKey,
		AllowExec:     benchAllowExec,
		Shell:         cfg.Shell,
	}

	ctx := context.Background()
	report, err := bench.RunRounds(ctx, scenarios, runCfg, benchRounds)
	if err != nil {
		return fmt.Errorf("bench run: %w", err)
	}

	fmt.Print(report.String())
	fmt.Print(report.Table())

	if report.AllPassed() {
		fmt.Println("GATE_PASS")
		return nil
	}
	fmt.Println("GATE_FAIL")
	return fmt.Errorf("some scenarios did not pass")
}
