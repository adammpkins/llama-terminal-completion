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
	benchScenario  []string
)

var benchCmd = &cobra.Command{
	Use:   "bench",
	Short: "Reliability benchmark harness (experimental; build with -tags bench)",
	Long: `Run scripted reliability scenarios against a model endpoint to measure
tool-calling reliability (malformed JSON, unknown tools, truncation, false
calls, non-convergence).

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
	benchRunCmd.Flags().StringVar(&benchEndpoint, "endpoint", "", "API endpoint URL (required)")
	benchRunCmd.Flags().StringVarP(&benchModel, "model", "m", "", "Model name to use (required)")
	benchRunCmd.Flags().IntVar(&benchMaxIter, "max-iterations", 0, "Max agent iterations per scenario (0 = default)")
	benchRunCmd.Flags().StringSliceVar(&benchScenario, "scenario", nil, "Run only named scenarios (default: all standard scenarios)")
	_ = benchRunCmd.MarkFlagRequired("endpoint")
	_ = benchRunCmd.MarkFlagRequired("model")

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

	all := bench.StandardScenarios()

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

	// Clear Responses so scenarios run against the live endpoint rather than
	// the scripted mock server. The scorer still works because it inspects the
	// actual audit trail and event stream produced by the live run.
	for i := range scenarios {
		scenarios[i].Responses = nil
	}

	cfg := bench.RunnerConfig{
		Endpoint:      benchEndpoint,
		Model:         benchModel,
		MaxIterations: benchMaxIter,
		Yes:           true,
		Shell:         cfg.Shell,
	}

	ctx := context.Background()
	report, err := bench.RunAll(ctx, scenarios, cfg)
	if err != nil {
		return fmt.Errorf("bench run: %w", err)
	}

	fmt.Print(report.String())

	if report.AllPassed() {
		fmt.Println("GATE_PASS")
		return nil
	}
	fmt.Println("GATE_FAIL")
	return fmt.Errorf("some scenarios did not pass")
}
