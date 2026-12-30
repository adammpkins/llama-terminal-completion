package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/hardware"
	"github.com/adammpkins/llama-terminal-completion/internal/wsl"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// setupYes holds the --yes flag: accept the preselected answers, but never
// install Ollama.
var setupYes bool

var setupCmd = &cobra.Command{
	Annotations: createsConfig,
	Use:         "setup",
	Short:       "Find a model server, download a starter model, and save the config",
	Long: `Set up LlamaTerm from scratch: find a local model server (or help
install Ollama), pick a starter model for this machine, download it, and
save the result to your config file.

Every step says what it will do and asks first. --yes accepts the
preselected answers but never installs Ollama. Without a terminal and
without --yes, lt setup only reports what it found and what to do next.`,
	RunE: runSetup,
}

func init() {
	rootCmd.AddCommand(setupCmd)
	setupCmd.Flags().BoolVarP(&setupYes, "yes", "y", false, "Accept the preselected answers; never installs Ollama")
}

// Seams: every outside effect of lt setup sits behind a package variable so
// tests can replace servers, commands, ports, hardware and terminal checks.
var (
	setupOllamaPort   = 11434
	setupLMStudioPort = 1234
	setupLlamaCPPPort = 8080
	setupVLLMPort     = 8000

	setupProbeTimeout = time.Second

	setupServerCandidates = defaultSetupServerCandidates
	setupHTTPClient       = &http.Client{}

	setupDetectHardware = hardware.Detect
	setupStarterChoices = hardware.Starter

	setupIsTerminal   = func() bool { return isTerminalOutput() && !stdinStatFunc() }
	setupGoos         = currentGoos
	setupLookPath     = exec.LookPath
	setupRunInstaller = runInstaller

	setupWaitForPort   = 60 * time.Second
	setupPollInterval  = 500 * time.Millisecond
	setupSleep         = time.Sleep
	setupNow           = time.Now
	setupNotifyContext = signal.NotifyContext
	setupPromptReader  = bufio.NewReader(os.Stdin)
	setupCheckModel    = checkModelReply
	setupWSLDetect     = wsl.Detect
	setupWindow        = askWindow
)

func askWindow(ctx context.Context, baseURL, key, model string) int {
	return client.NewClient(baseURL, key, model).DiscoverContextWindow(ctx)
}

func currentGoos() string { return runtime.GOOS }

// probeTarget is one server lt setup probes for /models.
type probeTarget struct {
	name   string
	url    string
	key    string
	ollama bool
}

// foundServer is a probeTarget that answered, with its model list.
type foundServer struct {
	name   string
	url    string
	models []string
	ollama bool
}

// setupOption is one answer to "what would you like to do": download a
// starter model through Ollama, or use a model a found server already has.
type setupOption struct {
	label       string
	model       string
	baseURL     string
	download    bool
	sizeGB      float64
	preselected bool
}

// defaultSetupServerCandidates lists the servers to probe, in order: the
// configured base_url (when set and not the Ollama default), then the usual
// localhost ports.
func defaultSetupServerCandidates(c *config.Config) []probeTarget {
	var out []probeTarget
	if c != nil && c.BaseURL != "" {
		u := strings.TrimSuffix(c.BaseURL, "/")
		if u != ollamaBaseURL() {
			out = append(out, probeTarget{name: "configured", url: u, key: c.APIKey})
		}
	}
	for _, t := range []probeTarget{
		{name: "ollama", url: ollamaBaseURL(), ollama: true},
		{name: "lm studio", url: fmt.Sprintf("http://localhost:%d/v1", setupLMStudioPort)},
		{name: "llama.cpp", url: fmt.Sprintf("http://localhost:%d/v1", setupLlamaCPPPort)},
		{name: "vllm", url: fmt.Sprintf("http://localhost:%d/v1", setupVLLMPort)},
	} {
		if len(out) == 0 || out[0].url != t.url {
			out = append(out, t)
		}
	}
	return out
}

// ollamaBaseURL is the OpenAI-compatible base URL of the local Ollama.
func ollamaBaseURL() string {
	return fmt.Sprintf("http://localhost:%d/v1", setupOllamaPort)
}

// runSetup walks a new user from nothing to a working model.
func runSetup(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	mode := setupMode()

	servers := findServers()
	if len(servers) == 0 {
		continued, err := noServerFlow(ctx, out, mode)
		if err != nil {
			return err
		}
		if !continued {
			return nil
		}
		servers = findServers()
	}
	printFoundServers(out, servers)

	info := setupDetectHardware(ctx)
	choices, note := setupStarterChoices(info)
	printHardware(out, info)
	printChoices(out, choices, note)

	options := buildOptions(servers, choices, cfg.BaseURL, cfg.Model)
	if len(options) == 0 {
		return errors.New("the servers found have no models: load one there, or start Ollama, and run lt setup again")
	}
	if mode == "report" {
		printReportTail(out)
		return nil
	}

	chosen, err := chooseOption(out, mode, options)
	if err != nil {
		return err
	}
	if chosen.download {
		if err := pullModel(ctx, out, chosen.baseURL, chosen.model, chosen.sizeGB); err != nil {
			return err
		}
	}

	cfgPath := config.GetConfigPath()
	if err := saveConfigStep(out, mode, cfgPath, chosen.baseURL, chosen.model); err != nil {
		return err
	}
	cfg.BaseURL = chosen.baseURL
	cfg.Model = chosen.model

	wslNudge(out, cfgPath)

	if err := setupCheckModel(ctx, chosen.baseURL, cfg.APIKey, chosen.model); err != nil {
		_, _ = fmt.Fprintf(out, "The model did not answer: %v\n", err)
		_, _ = fmt.Fprintln(out, "Run lt doctor to check the setup.")
		return fmt.Errorf("model check failed: %w; run lt doctor", err)
	}
	ollama := slices.ContainsFunc(servers, func(s foundServer) bool { return s.ollama && s.url == chosen.baseURL })
	contextNudge(ctx, out, chosen.baseURL, cfg.APIKey, chosen.model, ollama)
	if _, replacedBy, err := config.CheckFile(cfgPath); err == nil && len(replacedBy) > 0 {
		_, _ = fmt.Fprintf(out, "Saved, but not in use: %s in your environment replaces what the file says. Unset it to use this setup.\n", strings.Join(replacedBy, ", "))
		return nil
	}
	_, _ = fmt.Fprintln(out, `Ready. Try: lt agent "what does this project do?"`)
	return nil
}

// setupMinWindow is the smallest context window lt agent works well with.
const setupMinWindow = 8192

// contextNudge warns when the server runs the model with a window too small
// for the agent. Call it after the model has answered: Ollama only reports
// the window of a loaded model.
func contextNudge(ctx context.Context, out io.Writer, baseURL, key, model string, ollama bool) {
	window := setupWindow(ctx, baseURL, key, model)
	if window <= 0 || window >= setupMinWindow {
		return
	}
	_, _ = fmt.Fprintf(out, "The server gives this model only %d tokens of context; lt agent needs at least %d.\n", window, setupMinWindow)
	_, _ = fmt.Fprintln(out, raiseContextHelp(ollama, setupGoos()))
}

// raiseContextHelp says how to give the model a larger context window.
func raiseContextHelp(ollama bool, goos string) string {
	if !ollama {
		return "Raise the context length to 32768 in the server's settings."
	}
	switch goos {
	case "windows":
		return "To raise it, run this, then quit Ollama from the tray and start it again:\n  setx OLLAMA_CONTEXT_LENGTH 32768"
	case "darwin":
		return "To raise it, run this, then quit Ollama and start it again:\n  launchctl setenv OLLAMA_CONTEXT_LENGTH 32768"
	default:
		return "To raise it, stop Ollama and start it with:\n  OLLAMA_CONTEXT_LENGTH=32768 ollama serve\nWhen it runs as a service: sudo systemctl edit ollama, add these lines, then restart it:\n  [Service]\n  Environment=\"OLLAMA_CONTEXT_LENGTH=32768\""
	}
}

// setupMode picks how lt setup talks to the user: auto accepts the
// preselected answers (--yes), report only prints findings without a
// terminal, interactive asks at every step.
func setupMode() string {
	if setupYes {
		return "auto"
	}
	if !setupIsTerminal() {
		return "report"
	}
	return "interactive"
}

// findServers probes every candidate in parallel, each with a short timeout,
// and returns the ones that answered with their model lists, in the order of
// the candidates.
func findServers() []foundServer {
	targets := setupServerCandidates(cfg)
	answers := make([]*foundServer, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), setupProbeTimeout)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url+"/models", nil)
			if err != nil {
				return
			}
			if t.key != "" {
				req.Header.Set("Authorization", "Bearer "+t.key)
			}
			resp, err := setupHTTPClient.Do(req)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var m modelsResponse
			if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m) != nil {
				return
			}
			found := &foundServer{name: t.name, url: t.url, ollama: t.ollama}
			for _, d := range m.Data {
				found.models = append(found.models, d.ID)
			}
			answers[i] = found
		}()
	}
	wg.Wait()
	var found []foundServer
	for _, a := range answers {
		if a != nil {
			found = append(found, *a)
		}
	}
	return found
}

// modelsResponse is the OpenAI-compatible /models answer.
type modelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// printFoundServers lists the servers that answered, with their models.
func printFoundServers(out io.Writer, servers []foundServer) {
	_, _ = fmt.Fprintln(out, "Found model servers:")
	for _, s := range servers {
		if len(s.models) > 0 {
			_, _ = fmt.Fprintf(out, "  %s (%s): %s\n", s.name, s.url, strings.Join(s.models, ", "))
			continue
		}
		_, _ = fmt.Fprintf(out, "  %s (%s): no models\n", s.name, s.url)
	}
}

// noServerFlow shows how to install Ollama, offers to run the installer
// (windows/darwin only, and never under --yes), then waits for the Ollama
// port. It reports whether a server came up.
func noServerFlow(ctx context.Context, out io.Writer, mode string) (bool, error) {
	goos := setupGoos()
	_, _ = fmt.Fprintln(out, "No model server found.")
	printInstallHelp(out, goos)

	installer := ""
	switch goos {
	case "windows":
		installer = "winget"
	case "darwin":
		installer = "brew"
	}
	if installer != "" {
		if _, err := setupLookPath(installer); err == nil {
			switch mode {
			case "auto":
				_, _ = fmt.Fprintln(out, "--yes never installs software; skipping the Ollama install.")
			case "report":
				_, _ = fmt.Fprintf(out, "To install it now, run: %s install %s\n", installer, installerArg(installer))
			default:
				ok, err := setupAskYesNo(out, "Install Ollama now with "+installer+"? [y/N]: ", false)
				if err != nil {
					return false, err
				}
				if ok {
					_, _ = fmt.Fprintf(out, "Installing Ollama with %s...\n", installer)
					if err := setupRunInstaller(ctx, installer, "install", installerArg(installer)); err != nil {
						return false, fmt.Errorf("installing Ollama: %w", err)
					}
				}
			}
		}
	}

	if mode == "report" {
		printReportTail(out)
		return false, nil
	}

	_, _ = fmt.Fprintf(out, "Waiting for Ollama on port %d...\n", setupOllamaPort)
	deadline := setupNow().Add(setupWaitForPort)
	for setupNow().Before(deadline) {
		if ollamaUp() {
			_, _ = fmt.Fprintln(out, "Ollama is up.")
			return true, nil
		}
		setupSleep(setupPollInterval)
	}
	return false, errors.New("no model server answered: install and start Ollama, then run lt setup again")
}

// installerArg is the package argument winget or brew needs for Ollama.
func installerArg(installer string) string {
	if installer == "winget" {
		return "Ollama.Ollama"
	}
	return "ollama"
}

// printInstallHelp shows how to install Ollama on this system.
func printInstallHelp(out io.Writer, goos string) {
	switch goos {
	case "windows":
		_, _ = fmt.Fprintln(out, "Install Ollama on Windows:")
		_, _ = fmt.Fprintln(out, "  winget install Ollama.Ollama")
	case "darwin":
		_, _ = fmt.Fprintln(out, "Install Ollama on macOS:")
		_, _ = fmt.Fprintln(out, "  brew install ollama")
	default:
		_, _ = fmt.Fprintln(out, "Install Ollama on Linux:")
		_, _ = fmt.Fprintln(out, "  https://ollama.com/download/linux")
	}
}

// runInstaller runs an installer command in the terminal, where it can show its
// progress and ask its own questions.
func runInstaller(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// ollamaUp reports whether the local Ollama answers on its port.
func ollamaUp() bool {
	ctx, cancel := context.WithTimeout(context.Background(), setupProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ollamaBaseURL()+"/models", nil)
	if err != nil {
		return false
	}
	resp, err := setupHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode == http.StatusOK
}

// printReportTail tells a non-interactive run what to do next.
func printReportTail(out io.Writer) {
	_, _ = fmt.Fprintln(out, "Run lt setup in a terminal to finish the setup.")
}

// printHardware shows what Detect read about this machine.
func printHardware(out io.Writer, info hardware.Info) {
	_, _ = fmt.Fprintln(out, "Your machine:")
	_, _ = fmt.Fprintf(out, "  RAM: %s GB\n", formatRAM(info.RAMGB))
	gpus := "none"
	if len(info.GPUs) > 0 {
		parts := make([]string, len(info.GPUs))
		for i, g := range info.GPUs {
			parts[i] = fmt.Sprintf("%s (%s GB)", g.Name, formatRAM(g.VRAMGB))
		}
		gpus = strings.Join(parts, ", ")
	}
	_, _ = fmt.Fprintf(out, "  GPU: %s\n", gpus)
	for _, n := range info.Notes {
		_, _ = fmt.Fprintf(out, "  note: %s\n", n)
	}
}

// formatRAM renders a gigabyte count without a useless .0.
func formatRAM(gb float64) string {
	s := strconv.FormatFloat(gb, 'f', 1, 64)
	return strings.TrimSuffix(strings.TrimSuffix(s, "0"), ".")
}

// gbText renders a download size in GB.
func gbText(gb float64) string {
	return strconv.FormatFloat(gb, 'g', -1, 64) + " GB"
}

// printChoices shows the starter choices: number, label, download size, why,
// and the facts of both side by side when there are two.
func printChoices(out io.Writer, choices []hardware.Choice, note string) {
	_, _ = fmt.Fprintln(out, "Starter models:")
	for i, c := range choices {
		mark := ""
		if c.Preselected {
			mark = " (recommended)"
		}
		_, _ = fmt.Fprintf(out, "  %d. %s - %s download%s\n", i+1, c.Label, gbText(c.DownloadGB), mark)
		_, _ = fmt.Fprintf(out, "     %s\n", c.Why)
	}
	if len(choices) == 2 {
		printFactTable(out, choices)
	}
	if note != "" {
		_, _ = fmt.Fprintf(out, "  note: %s\n", note)
	}
}

// printFactTable lays the facts of two choices out side by side.
func printFactTable(out io.Writer, choices []hardware.Choice) {
	names := make([]string, len(choices[0].Facts))
	width := 0
	for i, f := range choices[0].Facts {
		names[i] = f.Name
		if len(f.Name) > width {
			width = len(f.Name)
		}
	}
	w1 := len(choices[0].Label)
	for _, n := range names {
		w1 = max(w1, len(factValue(choices[0], n)))
	}
	_, _ = fmt.Fprintf(out, "  %-*s  %-*s  %s\n", width, "Fact", w1, choices[0].Label, choices[1].Label)
	for _, n := range names {
		_, _ = fmt.Fprintf(out, "  %-*s  %-*s  %s\n", width, n, w1, factValue(choices[0], n), factValue(choices[1], n))
	}
}

// factValue looks up one fact by name, or "-" when the choice lacks it.
func factValue(c hardware.Choice, name string) string {
	for _, f := range c.Facts {
		if f.Name == name {
			return f.Value
		}
	}
	return "-"
}

// buildOptions turns the found servers and the starter choices into the
// answers to "what would you like to do". Downloading goes through Ollama,
// so it is offered only when an Ollama server was found; models a found
// server already has are offered next to it. Exactly one option is
// preselected: the model in use when its server still has it, else the
// recommended starter choice, else the first option.
func buildOptions(servers []foundServer, choices []hardware.Choice, baseURL, model string) []setupOption {
	var opts []setupOption
	baseURL = strings.TrimSuffix(baseURL, "/")
	inUse, starter := -1, -1
	for _, s := range servers {
		if !s.ollama {
			continue
		}
		for _, c := range choices {
			if slices.Contains(s.models, c.Model) {
				continue // it is offered below, without a download
			}
			if c.Preselected {
				starter = len(opts)
			}
			opts = append(opts, setupOption{
				label:    fmt.Sprintf("Download %s (%s)", c.Label, gbText(c.DownloadGB)),
				model:    c.Model,
				baseURL:  s.url,
				download: true,
				sizeGB:   c.DownloadGB,
			})
		}
	}
	for _, s := range servers {
		for _, m := range s.models {
			if s.url == baseURL && m == model {
				inUse = len(opts)
			}
			for _, c := range choices {
				if s.ollama && c.Preselected && c.Model == m {
					starter = len(opts)
				}
			}
			opts = append(opts, setupOption{
				label:   fmt.Sprintf("Use %s from %s", m, s.name),
				model:   m,
				baseURL: s.url,
			})
		}
	}
	if len(opts) > 0 {
		opts[max(inUse, 0)].preselected = inUse >= 0
		if inUse < 0 {
			opts[max(starter, 0)].preselected = true
		}
	}
	return opts
}

// chooseOption lets the user pick an option. Auto mode takes the
// preselected one; interactive mode prints the list and reads a number,
// where Enter keeps the preselected one.
func chooseOption(out io.Writer, mode string, opts []setupOption) (setupOption, error) {
	preIdx := 0
	for i, o := range opts {
		if o.preselected {
			preIdx = i
			break
		}
	}
	if mode == "auto" {
		_, _ = fmt.Fprintf(out, "Selected: %s\n", opts[preIdx].label)
		return opts[preIdx], nil
	}
	_, _ = fmt.Fprintln(out, "What would you like to do?")
	for i, o := range opts {
		mark := ""
		if o.preselected {
			mark = " (recommended)"
		}
		_, _ = fmt.Fprintf(out, "  %d. %s%s\n", i+1, o.label, mark)
	}
	for {
		_, _ = fmt.Fprintf(out, "Which model? [%d]: ", preIdx+1)
		line, err := setupReadLine()
		if err != nil {
			return setupOption{}, err
		}
		if line == "" {
			return opts[preIdx], nil
		}
		n, err := strconv.Atoi(line)
		if err != nil || n < 1 || n > len(opts) {
			_, _ = fmt.Fprintf(out, "Enter a number between 1 and %d.\n", len(opts))
			continue
		}
		return opts[n-1], nil
	}
}

// setupReadLine reads one trimmed answer line. The end of the input is a
// refusal, not an empty answer: nothing is downloaded or saved after it.
func setupReadLine() (string, error) {
	line, err := setupPromptReader.ReadString('\n')
	if err != nil && line == "" {
		if errors.Is(err, io.EOF) {
			err = errors.New("setup cancelled")
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// setupAskYesNo prints prompt and reads a y/n answer; an empty answer takes
// the default.
func setupAskYesNo(out io.Writer, prompt string, defYes bool) (bool, error) {
	_, _ = fmt.Fprint(out, prompt)
	line, err := setupReadLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(line) {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return defYes, nil
	}
}

// pullProgress is one JSON line of Ollama's /api/pull stream.
type pullProgress struct {
	Status    string `json:"status"`
	Digest    string `json:"digest"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

// errDownloadCancelled is returned when the user interrupts a download; running
// lt setup again continues where Ollama left off.
var errDownloadCancelled = errors.New("download cancelled; run lt setup again to continue")

// pullModel downloads model through Ollama's POST /api/pull and redraws
// size, percent and speed on one line. An "error" field in the stream is
// shown and fails the download; Ctrl-C cancels it.
func pullModel(ctx context.Context, out io.Writer, baseURL, model string, sizeGB float64) error {
	_, _ = fmt.Fprintf(out, "Downloading %s (%s) from Ollama...\n", model, gbText(sizeGB))
	pctx, stop := setupNotifyContext(ctx, os.Interrupt)
	defer stop()
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, pullURL(baseURL), strings.NewReader(fmt.Sprintf(`{"name":%q}`, model)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := setupHTTPClient.Do(req)
	if err != nil {
		if errors.Is(pctx.Err(), context.Canceled) {
			return cancelPull(out)
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("ollama pull returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	// Every part of the model reports its own progress. The speed is measured
	// from where a part started, as an interrupted download goes on half-way.
	var part string
	var start time.Time
	var first int64
	done := false
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		var p pullProgress
		if err := json.Unmarshal(scanner.Bytes(), &p); err != nil {
			continue
		}
		if p.Error != "" {
			_, _ = fmt.Fprintln(out)
			return fmt.Errorf("ollama pull failed: %s", p.Error)
		}
		done = done || p.Status == "success"
		if p.Total <= 0 {
			continue
		}
		if start.IsZero() || p.Digest != part {
			part, start, first = p.Digest, setupNow(), p.Completed
		}
		var rate float64
		if elapsed := setupNow().Sub(start); elapsed > 0 {
			rate = float64(p.Completed-first) / elapsed.Seconds()
		}
		line := fmt.Sprintf("Downloading %s: %s / %s (%d%%) at %s",
			model, humanBytes(p.Completed), humanBytes(p.Total), percent(p.Completed, p.Total), humanRate(rate))
		_, _ = fmt.Fprintf(out, "\r%-79s", line)
	}
	if err := scanner.Err(); err != nil {
		_, _ = fmt.Fprintln(out)
		if errors.Is(pctx.Err(), context.Canceled) {
			return cancelPull(out)
		}
		return err
	}
	_, _ = fmt.Fprintln(out)
	if !done {
		return errors.New("the download ended early; run lt setup again to continue")
	}
	_, _ = fmt.Fprintf(out, "Downloaded %s.\n", model)
	return nil
}

// cancelPull ends the progress line and explains that re-running continues.
func cancelPull(out io.Writer) error {
	_, _ = fmt.Fprintln(out, "Download cancelled. Run lt setup again to continue.")
	return errDownloadCancelled
}

// pullURL maps an OpenAI-style base URL to Ollama's native /api/pull.
func pullURL(baseURL string) string {
	return strings.TrimSuffix(strings.TrimSuffix(baseURL, "/"), "/v1") + "/api/pull"
}

// percent is completed/total as a whole number, capped at 100.
func percent(completed, total int64) int {
	if total <= 0 {
		return 0
	}
	p := int(completed * 100 / total)
	if p > 100 {
		p = 100
	}
	return p
}

// humanBytes renders a byte count in B/KB/MB/GB/TB.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(1), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	s := strconv.FormatFloat(float64(n)/float64(div), 'f', 1, 64)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "0"), ".")
	return s + " " + []string{"KB", "MB", "GB", "TB"}[exp-1]
}

// humanRate renders a download speed in bytes per second.
func humanRate(bps float64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	return humanBytes(int64(bps)) + "/s"
}

// saveConfigStep shows the change to base_url and model, asks first, then
// writes the user config keeping everything else (yaml.v3 nodes keep
// comments), with a backup at config.yaml.bak.
func saveConfigStep(out io.Writer, mode, cfgPath, baseURL, model string) error {
	oldBase, oldModel, existed, err := readConfigValues(cfgPath)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Saving configuration to %s:\n", cfgPath)
	_, _ = fmt.Fprintf(out, "  base_url: %s (%s)\n", baseURL, changeWord(oldBase, baseURL, existed))
	_, _ = fmt.Fprintf(out, "  model: %s (%s)\n", model, changeWord(oldModel, model, existed))
	if existed {
		_, _ = fmt.Fprintf(out, "A backup will be written to %s.bak.\n", cfgPath)
	}
	if mode != "auto" {
		ok, err := setupAskYesNo(out, "Save? [Y/n]: ", true)
		if err != nil {
			return err
		}
		if !ok {
			_, _ = fmt.Fprintln(out, "Setup cancelled; configuration not changed.")
			return errors.New("setup cancelled; configuration not changed")
		}
	}
	if err := writeConfig(cfgPath, baseURL, model); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "Configuration saved.")
	return nil
}

// changeWord describes how a config value changes: new, unchanged, or was X.
func changeWord(old, new string, existed bool) string {
	if !existed || old == "" {
		return "new"
	}
	if old == new {
		return "unchanged"
	}
	return "was " + old
}

// readConfigValues reads base_url and model from the user config. A missing
// file is not an error.
func readConfigValues(cfgPath string) (oldBase, oldModel string, existed bool, err error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("read config: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "", "", false, fmt.Errorf("parse config: %w", err)
	}
	m, err := topLevelMapping(&doc)
	if err != nil {
		return "", "", false, err
	}
	b, _ := getYAMLString(m, "base_url")
	mod, _ := getYAMLString(m, "model")
	return b, mod, true, nil
}

// writeConfig sets base_url and model in the user config, keeping the rest
// of the file including comments, backs it up to config.yaml.bak, and writes
// it via a temporary file renamed into place (folder 0o700, file 0o600).
func writeConfig(cfgPath, baseURL, model string) error {
	old, err := os.ReadFile(cfgPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read config: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(old, &doc); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	blank := doc.Kind == 0
	mapping, err := topLevelMapping(&doc)
	if err != nil {
		return err
	}
	setYAMLString(mapping, "base_url", baseURL)
	setYAMLString(mapping, "model", model)
	var rendered bytes.Buffer
	enc := yaml.NewEncoder(&rendered)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("render config: %w", err)
	}
	text := rendered.Bytes()
	if blank && len(bytes.TrimSpace(old)) > 0 {
		// The parser drops the comments of a file without any keys.
		text = append(append(bytes.TrimSpace(old), "\n\n"...), text...)
	}
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config folder: %w", err)
	}
	if len(old) > 0 {
		if err := os.WriteFile(cfgPath+".bak", old, 0o600); err != nil {
			return fmt.Errorf("back up config: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".config.yaml-*")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(text); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set config permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close config: %w", err)
	}
	if err := os.Rename(name, cfgPath); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

// topLevelMapping returns the top-level mapping of a parsed document, adding
// an empty one when the file is new or blank.
func topLevelMapping(doc *yaml.Node) (*yaml.Node, error) {
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode}}
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		root.Kind, root.Tag, root.Value = yaml.MappingNode, "", ""
	}
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("the config file is not a yaml mapping")
	}
	return root, nil
}

// setYAMLString sets a string key in a mapping node, keeping the existing
// key and any comments around it.
func setYAMLString(m *yaml.Node, key, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			v := m.Content[i+1]
			v.Kind = yaml.ScalarNode
			v.Tag = "!!str"
			v.Style = 0
			v.Value = value
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	)
}

// getYAMLString reads a string key from a mapping node.
func getYAMLString(m *yaml.Node, key string) (string, bool) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1].Value, true
		}
	}
	return "", false
}

// wslNudge shows the one-time WSL hint on Windows, marked by a file next to
// the config so it appears only once.
func wslNudge(out io.Writer, cfgPath string) {
	if setupGoos() != "windows" {
		return
	}
	state := setupWSLDetect(context.Background())
	marker := filepath.Join(filepath.Dir(cfgPath), "wsl-hint-shown")
	now := setupNow()
	text, show := wsl.Nudge(setupGoos(), state, marker, now)
	if !show {
		return
	}
	_, _ = fmt.Fprint(out, text)
	if err := wsl.MarkShown(marker, now); err != nil {
		_, _ = fmt.Fprintf(out, "warning: could not record the WSL hint: %v\n", err)
	}
}

// checkModelReply asks the model one real question ("Reply with OK.") and
// reports whether it answered. The limit leaves room for models that think
// before they answer.
func checkModelReply(ctx context.Context, baseURL, apiKey, model string) error {
	c := client.NewClient(baseURL, apiKey, model)
	resp, err := c.ChatCompletionWithOptions([]client.ChatMessage{{Role: "user", Content: "Reply with OK."}},
		client.CompletionOptions{MaxTokens: 2048, Context: ctx})
	if err != nil {
		return err
	}
	if len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "" {
		return errors.New("the model returned an empty reply")
	}
	return nil
}

// firstRunHint points a brand-new user at lt setup. It returns the hint line
// when the model server refused the connection and no config file exists
// yet - the signature of "nothing installed" - and "" otherwise.
func firstRunHint(cfgPath string, err error) string {
	if !isConnRefused(err) {
		return ""
	}
	if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
		return ""
	}
	return "No model server answered. Run `lt setup` to get one running."
}

// isConnRefused reports whether err wraps a refused TCP connection.
func isConnRefused(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	// On Windows the real error is WSAECONNREFUSED; Go's ECONNREFUSED is a
	// made-up number there.
	return errno == syscall.ECONNREFUSED || runtime.GOOS == "windows" && errno == 10061
}
