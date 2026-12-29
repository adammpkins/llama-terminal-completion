package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/offline"
)

var packFlags struct {
	model     string
	add       []string
	modelsDir string
	yes       bool
}

var packCmd = &cobra.Command{
	Use:   "pack",
	Short: "Carry lt and a model to a computer without a network",
	Long: `Carry lt and a model to a computer without a network.

On a connected computer, put lt, an Ollama model and Ollama's installer into a
folder, for example on a USB stick (exFAT or NTFS: FAT32 cannot hold files
over 4 GB):

  lt pack make E:\lt-pack --model gemma4:12b --add OllamaSetup.exe

On the other one, install Ollama from that folder, then run there:

  .\lt.exe pack install

Installing checks every file first and downloads nothing.`,
}

func init() {
	mk := &cobra.Command{Use: "make <folder>", Short: "Fill a folder with lt, a model and checksums", Args: cobra.ExactArgs(1), RunE: packMake}
	mk.Flags().StringVar(&packFlags.model, "model", "", "Ollama model to take along (default: the model in the config)")
	mk.Flags().StringArrayVar(&packFlags.add, "add", nil, "another file to take along, such as Ollama's installer; can be repeated")
	in := &cobra.Command{Use: "install [folder]", Short: "Check a pack, give its model to Ollama and save the config", Args: cobra.MaximumNArgs(1), RunE: packInstall, Annotations: createsConfig}
	in.Flags().BoolVarP(&packFlags.yes, "yes", "y", false, "save the config without asking")
	for _, c := range []*cobra.Command{mk, in} {
		c.Flags().StringVar(&packFlags.modelsDir, "models-dir", "", "folder Ollama keeps its models in (default: $OLLAMA_MODELS, else ~/.ollama/models)")
		packCmd.AddCommand(c)
	}
	rootCmd.AddCommand(packCmd)
}

var packProgram = os.Executable

func packModelsDir() (string, error) {
	if packFlags.modelsDir != "" {
		return packFlags.modelsDir, nil
	}
	return offline.ModelsDir()
}

func packProgress(w io.Writer) func(string, int64) {
	return func(name string, size int64) { _, _ = fmt.Fprintf(w, "%s (%s)\n", name, humanBytes(size)) }
}

func packMake(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	models, err := packModelsDir()
	if err != nil {
		return err
	}
	name := packFlags.model
	if name == "" {
		name = cfg.Model
	}
	exe, err := packProgram()
	if err != nil {
		return err
	}
	info := offline.Info{Model: name, Version: Version}
	if err := offline.Make(ctx, args[0], models, info, append([]string{exe}, packFlags.add...), packProgress(cmd.ErrOrStderr())); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "The pack is in %s. Its README.txt says what to do on the other computer.\n", args[0])
	if len(packFlags.add) == 0 {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "It has no installer for Ollama: https://ollama.com/download, then add it with --add.")
	}
	return nil
}

func packInstall(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	info, err := offline.Read(dir)
	if err != nil {
		return err
	}
	models, err := packModelsDir()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if err := offline.Install(ctx, dir, models, packProgress(cmd.ErrOrStderr())); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s is in %s.\n", info.Model, models)
	mode := "interactive"
	if packFlags.yes {
		mode = "auto"
	}
	if err := saveConfigStep(out, mode, config.GetConfigPath(), ollamaBaseURL(), info.Model); err != nil {
		return err
	}
	if !ollamaUp() {
		_, _ = fmt.Fprintln(out, "Ollama is not running: install or start it, then check everything with: lt doctor")
		return nil
	}
	if err := setupCheckModel(ctx, ollamaBaseURL(), "", info.Model); err != nil {
		return fmt.Errorf("ollama has the model but it does not answer: %w; if Ollama is a system service, its models are in another folder: see --models-dir", err)
	}
	contextNudge(ctx, out, ollamaBaseURL(), "", info.Model, true)
	_, _ = fmt.Fprintln(out, `Ready. Try: lt agent "what does this project do?"`)
	return nil
}
