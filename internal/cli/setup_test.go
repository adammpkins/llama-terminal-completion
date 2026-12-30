package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/hardware"
	"github.com/adammpkins/llama-terminal-completion/internal/wsl"
)

// resetSetup puts every lt setup seam back to its production value.
func resetSetup(t *testing.T) {
	t.Helper()
	terminal := setupIsTerminal
	t.Cleanup(func() {
		setupYes = false
		setupOllamaPort = 11434
		setupLMStudioPort = 1234
		setupLlamaCPPPort = 8080
		setupVLLMPort = 8000
		setupProbeTimeout = time.Second
		setupServerCandidates = defaultSetupServerCandidates
		setupDetectHardware = hardware.Detect
		setupStarterChoices = hardware.Starter
		setupIsTerminal = terminal
		setupGoos = currentGoos
		setupLookPath = exec.LookPath
		setupRunInstaller = runInstaller
		setupWaitForPort = 60 * time.Second
		setupPollInterval = 500 * time.Millisecond
		setupSleep = time.Sleep
		setupNow = time.Now
		setupNotifyContext = signal.NotifyContext
		setupPromptReader = bufio.NewReader(os.Stdin)
		setupCheckModel = checkModelReply
		setupWSLDetect = wsl.Detect
		setupWindow = askWindow
	})
}

// runSetupCaptured points setupCmd's output at a buffer for the test.
func runSetupCaptured(t *testing.T) *strings.Builder {
	t.Helper()
	var buf strings.Builder
	setupCmd.SetOut(&buf)
	t.Cleanup(func() { setupCmd.SetOut(nil) })
	return &buf
}

// setupReader feeds canned answers to the prompts.
func setupReader(t *testing.T, answers string) {
	t.Helper()
	setupPromptReader = bufio.NewReader(strings.NewReader(answers))
}

// deadURL returns the address of a closed test server: connections to it are
// refused, and no real service can sit there.
func deadURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	u := srv.URL
	srv.Close()
	return u
}

// portOf extracts the port of a 127.0.0.1 test server URL.
func portOf(t *testing.T, raw string) int {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// configuredCandidates probes only the sandbox's mock server, so no test
// touches a real localhost port.
func configuredCandidates(c *config.Config) []probeTarget {
	return []probeTarget{{name: "configured", url: c.BaseURL}}
}

// ramMachine is a Detect result with no graphics card.
func ramMachine(context.Context) hardware.Info {
	return hardware.Info{RAMGB: 31.7}
}

func TestSetupCmdFirstRunHint(t *testing.T) {
	refused := &url.Error{
		Op:  "Get",
		URL: "http://localhost:11434/v1/models",
		Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED},
	}
	path := filepath.Join(t.TempDir(), "config.yaml")

	// The operating system's own error, which is not ECONNREFUSED on Windows.
	if _, err := http.Get(deadURL(t)); firstRunHint(path, fmt.Errorf("request failed: %w", err)) == "" {
		t.Errorf("no hint for a real refusal: %v", err)
	}
	if got := firstRunHint(path, refused); got != "No model server answered. Run `lt setup` to get one running." {
		t.Errorf("hint without config = %q", got)
	}
	if err := os.WriteFile(path, []byte("model: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := firstRunHint(path, refused); got != "" {
		t.Errorf("hint with a config file = %q, want empty", got)
	}
	if got := firstRunHint(path, errors.New("timeout")); got != "" {
		t.Errorf("hint for another error = %q, want empty", got)
	}
	if got := firstRunHint(path, nil); got != "" {
		t.Errorf("hint for nil = %q, want empty", got)
	}
}

func TestSetupCmdReportsWithoutATerminal(t *testing.T) {
	resetSetup(t)
	bodies, _ := agentSandbox(t)
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return false }

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("report mode must not fail: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"Found model servers:",
		"configured (" + cfg.BaseURL + "): test-model",
		"Your machine:",
		"RAM: 31.7 GB",
		"GPU: none",
		"Starter models:",
		"1. Qwen 3.5 4B - 3.4 GB download (recommended)",
		"no graphics card detected; the model will be slow without a graphics card",
		"Run lt setup in a terminal to finish the setup.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Which model?") || strings.Contains(got, "Save?") {
		t.Errorf("report mode must not ask questions:\n%s", got)
	}
	if len(*bodies) != 0 {
		t.Errorf("report mode must not call the model, got %d requests", len(*bodies))
	}
}

func TestSetupCmdShowsAFactTableForTwoChoices(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = func(context.Context) hardware.Info {
		return hardware.Info{GPUs: []hardware.GPU{{Name: "RTX 4060", VRAMGB: 16}}, RAMGB: 31.7}
	}
	setupIsTerminal = func() bool { return false }

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("report mode must not fail: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"1. Gemma 4 12B - 8 GB download (recommended)",
		"2. Qwen 3.5 9B - 6.6 GB download",
		"Editing files",
		"14 of 15",
		"12 of 15",
		"System RAM while editing",
		"12.4 GB",
		"2.8 GB",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("fact table missing %q in:\n%s", want, got)
		}
	}
}

func TestSetupCmdUsesAnExistingModel(t *testing.T) {
	resetSetup(t)
	bodies, configDir := agentSandbox(t, answer("OK"))
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"What would you like to do?",
		"1. Use test-model from configured (recommended)",
		"Which model? [1]: ",
		"base_url: " + cfg.BaseURL + " (new)",
		"model: test-model (new)",
		"Configuration saved.",
		`Ready. Try: lt agent "what does this project do?"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wantFile := "base_url: " + cfg.BaseURL + "\nmodel: test-model\n"
	if string(data) != wantFile {
		t.Errorf("config file = %q, want %q", data, wantFile)
	}
	if _, err := os.Stat(filepath.Join(configDir, "config.yaml.bak")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a fresh config must not get a backup")
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "Reply with OK.") {
		t.Errorf("final check sent %d requests: %v", len(*bodies), *bodies)
	}
}

func TestSetupCmdKeepsCommentsAndBacksUp(t *testing.T) {
	resetSetup(t)
	bodies, configDir := agentSandbox(t, answer("OK"))
	out := runSetupCaptured(t)
	cfgPath := filepath.Join(configDir, "config.yaml")
	original := "# keep me\nmodel: old-model\nmax_tokens: 42\n"
	put(t, cfgPath, original)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"model: test-model (was old-model)",
		"A backup will be written to " + cfgPath + ".bak.",
		"Configuration saved.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# keep me", "max_tokens: 42", "model: test-model", "base_url: " + cfg.BaseURL} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config lost %q; now:\n%s", want, data)
		}
	}
	bak, err := os.ReadFile(cfgPath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if string(bak) != original {
		t.Errorf("backup = %q, want the original %q", bak, original)
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "Reply with OK.") {
		t.Errorf("final check sent %d requests: %v", len(*bodies), *bodies)
	}
}

func TestSetupCmdWSLNudgeOnce(t *testing.T) {
	resetSetup(t)
	_, configDir := agentSandbox(t, answer("OK"), answer("OK"))
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "windows" }
	setupWSLDetect = func(context.Context) wsl.State {
		return wsl.State{Installed: true, Distro: "Ubuntu", Ollama: "running"}
	}
	setupReader(t, "\n\n")

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("first run failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"lt tip: run lt from inside WSL2",
		"Ollama is already running in Ubuntu.",
		"wsl -d Ubuntu -- lt",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("first run missing %q in:\n%s", want, out.String())
		}
	}
	marker := filepath.Join(configDir, "wsl-hint-shown")
	if data, err := os.ReadFile(marker); err != nil {
		t.Fatalf("marker missing: %v", err)
	} else if len(data) == 0 {
		t.Error("marker is empty")
	}

	out.Reset()
	setupReader(t, "\n\n")
	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("second run failed: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "lt tip:") {
		t.Errorf("the WSL hint must show only once:\n%s", out.String())
	}
}

// ollamaSrv builds a mock Ollama: /v1/models lists no models, POST /api/pull
// streams the given JSON lines, and /v1/chat/completions answers OK.
func ollamaSrv(t *testing.T, pullLines ...string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/pull":
			for _, l := range pullLines {
				_, _ = io.WriteString(w, l+"\n")
			}
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = io.WriteString(w, `{"data":[]}`)
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			_, _ = io.WriteString(w, answer("OK"))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestSetupCmdDownloadsThroughOllama(t *testing.T) {
	resetSetup(t)
	_, configDir := agentSandbox(t)
	out := runSetupCaptured(t)
	ollama := ollamaSrv(t,
		`{"status":"pulling manifest"}`,
		`{"status":"downloading","total":104857600,"completed":52428800}`,
		`{"status":"downloading","total":104857600,"completed":104857600}`,
		`{"status":"success"}`,
	)
	t.Cleanup(ollama.Close)
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: ollama.URL + "/v1", ollama: true}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")
	setupWindow = func(context.Context, string, string, string) int { return 4096 }

	// A fake clock. The part starts at 50 MB of an earlier try, so the second
	// line has 50 MB in 2 s.
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stamps := []time.Time{t0, t0, t0.Add(2 * time.Second)}
	var i int
	setupNow = func() time.Time {
		if i >= len(stamps) {
			return stamps[len(stamps)-1]
		}
		s := stamps[i]
		i++
		return s
	}

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"Downloading qwen3.5:4b (3.4 GB) from Ollama...",
		"50 MB / 100 MB (50%) at 0 B/s",
		"100 MB / 100 MB (100%) at 25 MB/s",
		"Downloaded qwen3.5:4b.",
		"only 4096 tokens of context; lt agent needs at least 8192",
		"OLLAMA_CONTEXT_LENGTH=32768 ollama serve",
		"Configuration saved.",
		`Ready. Try: lt agent "what does this project do?"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wantFile := "base_url: " + ollama.URL + "/v1\nmodel: qwen3.5:4b\n"
	if string(data) != wantFile {
		t.Errorf("config file = %q, want %q", data, wantFile)
	}
}

func TestSetupCmdPullStreamError(t *testing.T) {
	resetSetup(t)
	_, configDir := agentSandbox(t)
	runSetupCaptured(t)
	ollama := ollamaSrv(t, `{"error":"manifest not found"}`)
	t.Cleanup(ollama.Close)
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: ollama.URL + "/v1", ollama: true}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n")

	err := runSetup(setupCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "ollama pull failed: manifest not found") {
		t.Fatalf("err = %v, want ollama pull failed: manifest not found", err)
	}
	if _, statErr := os.Stat(filepath.Join(configDir, "config.yaml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("a failed download must not save the config")
	}
}

func TestSetupCmdPullCancel(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	out := runSetupCaptured(t)
	reqStarted := make(chan struct{})
	release := make(chan struct{})
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/pull" {
			close(reqStarted)
			// A cancelled client does not cancel the server-side request
			// context of an in-flight HTTP/1.1 request, so the test releases
			// the handler once it has what it needs.
			<-release
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ollama.Close)
	fire := make(chan struct{})
	setupNotifyContext = func(parent context.Context, sig ...os.Signal) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(parent)
		go func() { <-fire; cancel() }()
		return ctx, cancel
	}
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: ollama.URL + "/v1", ollama: true}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")

	errCh := make(chan error, 1)
	go func() { errCh <- runSetup(setupCmd, nil) }()
	<-reqStarted
	close(fire)
	err := <-errCh
	close(release)
	if !errors.Is(err, errDownloadCancelled) {
		t.Fatalf("err = %v, want download cancelled", err)
	}
	if !strings.Contains(out.String(), "Download cancelled. Run lt setup again to continue.") {
		t.Errorf("output = %s", out.String())
	}
}

func TestSetupCmdInstallsOllamaWhenAsked(t *testing.T) {
	resetSetup(t)
	agentSandbox(t, answer("OK"))
	out := runSetupCaptured(t)
	up := ollamaSrv(t, `{"status":"success"}`)
	t.Cleanup(up.Close)
	setupOllamaPort = portOf(t, up.URL)
	dead := deadURL(t)
	var installed []string
	setupServerCandidates = func(*config.Config) []probeTarget {
		if installed != nil {
			return []probeTarget{{name: "ollama", url: ollamaBaseURL(), ollama: true}}
		}
		return []probeTarget{{name: "ollama", url: dead}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "windows" }
	setupWSLDetect = func(context.Context) wsl.State { return wsl.State{} }
	setupLookPath = func(string) (string, error) { return "C:\\winget.exe", nil }
	setupRunInstaller = func(ctx context.Context, name string, args ...string) error {
		installed = append([]string{name}, args...)
		return nil
	}
	setupWaitForPort = 5 * time.Second
	setupPollInterval = 10 * time.Millisecond
	setupReader(t, "y\n\n\n")

	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out.String())
	}
	if len(installed) != 3 || installed[0] != "winget" || installed[1] != "install" || installed[2] != "Ollama.Ollama" {
		t.Fatalf("installer args = %v, want [winget install Ollama.Ollama]", installed)
	}
	got := out.String()
	for _, want := range []string{
		"No model server found.",
		"winget install Ollama.Ollama",
		"Install Ollama now with winget? [y/N]: ",
		"Installing Ollama with winget...",
		fmt.Sprintf("Waiting for Ollama on port %d...", setupOllamaPort),
		"Ollama is up.",
		"Downloading qwen3.5:4b (3.4 GB) from Ollama...",
		"Configuration saved.",
		`Ready. Try: lt agent "what does this project do?"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
}

func TestSetupCmdDeclinesInstallThenTimesOut(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	out := runSetupCaptured(t)
	dead := deadURL(t)
	setupOllamaPort = portOf(t, dead)
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: dead}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "windows" }
	setupLookPath = func(string) (string, error) { return "C:\\winget.exe", nil }
	var called bool
	setupRunInstaller = func(ctx context.Context, name string, args ...string) error {
		called = true
		return nil
	}
	setupWaitForPort = 50 * time.Millisecond
	setupPollInterval = 10 * time.Millisecond
	setupReader(t, "n\n")

	err := runSetup(setupCmd, nil)
	if called {
		t.Error("answering no must not run the installer")
	}
	wantErr := "no model server answered: install and start Ollama, then run lt setup again"
	if err == nil || err.Error() != wantErr {
		t.Fatalf("err = %v, want %q", err, wantErr)
	}
	got := out.String()
	for _, want := range []string{
		"Install Ollama now with winget? [y/N]: ",
		fmt.Sprintf("Waiting for Ollama on port %d...", setupOllamaPort),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
}

func TestSetupCmdYesNeverInstalls(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	out := runSetupCaptured(t)
	dead := deadURL(t)
	setupYes = true
	setupOllamaPort = portOf(t, dead)
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: dead}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "windows" }
	setupLookPath = func(string) (string, error) { return "C:\\winget.exe", nil }
	var called bool
	setupRunInstaller = func(ctx context.Context, name string, args ...string) error {
		called = true
		return nil
	}
	setupWaitForPort = 50 * time.Millisecond
	setupPollInterval = 10 * time.Millisecond

	err := runSetup(setupCmd, nil)
	if called {
		t.Error("--yes must never install Ollama")
	}
	wantErr := "no model server answered: install and start Ollama, then run lt setup again"
	if err == nil || err.Error() != wantErr {
		t.Fatalf("err = %v, want %q", err, wantErr)
	}
	got := out.String()
	if !strings.Contains(got, "--yes never installs software; skipping the Ollama install.") {
		t.Errorf("output missing the --yes notice in:\n%s", got)
	}
	if strings.Contains(got, "Install Ollama now with") {
		t.Errorf("--yes must not ask about installing:\n%s", got)
	}
}

func TestSetupCmdShowsInstallHelpWithoutOffering(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	out := runSetupCaptured(t)
	dead := deadURL(t)
	setupOllamaPort = portOf(t, dead)
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "ollama", url: dead}}
	}
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	setupWaitForPort = 50 * time.Millisecond
	setupPollInterval = 10 * time.Millisecond

	for goos, wants := range map[string][]string{
		"linux":  {"Install Ollama on Linux:", "https://ollama.com/download/linux"},
		"darwin": {"Install Ollama on macOS:", "brew install ollama"},
	} {
		out.Reset()
		g := goos
		setupGoos = func() string { return g }
		if err := runSetup(setupCmd, nil); err == nil {
			t.Fatalf("%s: expected the wait to time out", goos)
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s output missing %q in:\n%s", goos, want, out.String())
			}
		}
		if strings.Contains(out.String(), "Install Ollama now with") {
			t.Errorf("%s: no offer when the installer command is missing:\n%s", goos, out.String())
		}
	}
}

func TestSetupCmdReportsAFailingModelCheck(t *testing.T) {
	resetSetup(t)
	bodies, configDir := agentSandbox(t, toolCall("run_command", `{"command":"echo hi"}`))
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")

	err := runSetup(setupCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "model check failed") || !strings.Contains(err.Error(), "run lt doctor") {
		t.Fatalf("err = %v, want model check failed ... run lt doctor", err)
	}
	got := out.String()
	for _, want := range []string{
		"Configuration saved.",
		"The model did not answer:",
		"Run lt doctor to check the setup.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Ready.") {
		t.Errorf("must not claim ready after a failed check:\n%s", got)
	}
	if _, statErr := os.Stat(filepath.Join(configDir, "config.yaml")); statErr != nil {
		t.Error("the config must be saved even when the check fails")
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "Reply with OK.") {
		t.Errorf("check sent %d requests: %v", len(*bodies), *bodies)
	}
}

func TestSetupCmdServersInOrderWithTheKey(t *testing.T) {
	resetSetup(t)
	server := func(model string, delay time.Duration, key string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(delay)
			if got := r.Header.Get("Authorization"); got != key {
				t.Errorf("%s got the key %q, want %q", model, got, key)
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"`+model+`"}]}`)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	slow, fast := server("slow", 40*time.Millisecond, "Bearer secret"), server("fast", 0, "")
	setupServerCandidates = func(*config.Config) []probeTarget {
		return []probeTarget{{name: "a", url: slow.URL, key: "secret"}, {name: "b", url: fast.URL}}
	}
	got := findServers()
	if len(got) != 2 || got[0].models[0] != "slow" || got[1].models[0] != "fast" {
		t.Errorf("servers = %+v", got)
	}
}

func TestSetupCmdCandidates(t *testing.T) {
	got := defaultSetupServerCandidates(&config.Config{BaseURL: "http://localhost:1234/v1/", APIKey: "k"})
	if len(got) != 4 || got[0].name != "configured" || got[0].key != "k" || got[1].name != "ollama" || got[2].name != "llama.cpp" {
		t.Errorf("a configured LM Studio is probed twice: %+v", got)
	}
	got = defaultSetupServerCandidates(&config.Config{BaseURL: ollamaBaseURL(), APIKey: "k"})
	if len(got) != 4 || !got[0].ollama {
		t.Errorf("candidates = %+v", got)
	}
}

func TestSetupCmdPreselects(t *testing.T) {
	choices := []hardware.Choice{{Model: "big", Label: "Big", Preselected: true}, {Model: "small", Label: "Small"}}
	servers := []foundServer{
		{name: "configured", url: "http://c/v1", models: []string{"x", "mine"}},
		{name: "ollama", url: "http://o/v1", models: []string{"other", "big"}, ollama: true},
	}
	pick := func(opts []setupOption) (got setupOption) {
		n := 0
		for _, o := range opts {
			if o.preselected {
				got = o
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d options are preselected in %+v", n, opts)
		}
		return got
	}
	if got := pick(buildOptions(servers, choices, "http://c/v1/", "mine")); got.model != "mine" || got.download {
		t.Errorf("a working setup must stay the default, got %+v", got)
	}
	opts := buildOptions(servers, choices, "http://c/v1", "gone")
	if got := pick(opts); got.model != "big" || got.download {
		t.Errorf("a starter that is already there must not be downloaded, got %+v", got)
	}
	if len(opts) != 5 || !opts[0].download || opts[0].model != "small" {
		t.Errorf("options = %+v", opts)
	}
	servers[1].models = nil
	if got := pick(buildOptions(servers, choices, "", "")); got.model != "big" || !got.download {
		t.Errorf("got %+v", got)
	}
	if got := pick(buildOptions(servers[:1], choices, "", "")); got.model != "x" {
		t.Errorf("got %+v", got)
	}
	if got := buildOptions(nil, choices, "", ""); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestSetupCmdEndOfInputStops(t *testing.T) {
	resetSetup(t)
	bodies, configDir := agentSandbox(t)
	runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	for _, input := range []string{"", "1\n"} {
		setupReader(t, input)
		if err := runSetup(setupCmd, nil); err == nil || err.Error() != "setup cancelled" {
			t.Errorf("input %q: err = %v", input, err)
		}
	}
	if _, err := os.Stat(filepath.Join(configDir, "config.yaml")); err == nil || len(*bodies) != 0 {
		t.Error("the end of the input counted as a yes")
	}
}

func TestSetupCmdDownloadThatEndsEarly(t *testing.T) {
	resetSetup(t)
	srv := ollamaSrv(t, `{"status":"downloading","total":100,"completed":40}`)
	defer srv.Close()
	err := pullModel(t.Context(), io.Discard, srv.URL+"/v1", "m", 1)
	if err == nil || !strings.Contains(err.Error(), "ended early") {
		t.Errorf("err = %v", err)
	}
}

func TestSetupCmdWriteConfigKeepsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for old, want := range map[string]string{
		"# top\n\n# about the model\nmodel: a # why\nmodels:\n  quick:\n    model: b\n# end\n": "# top\n\n# about the model\nmodel: new # why\nmodels:\n  quick:\n    model: b\n# end\n\nbase_url: http://s\n",
		"# only a comment\n": "# only a comment\n\nbase_url: http://s\nmodel: new\n",
		"":                   "base_url: http://s\nmodel: new\n",
	} {
		put(t, path, old)
		if err := writeConfig(path, "http://s", "new"); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%q became\n%q, want\n%q", old, got, want)
		}
	}
	put(t, path, "- a list\n")
	if err := writeConfig(path, "http://s", "new"); err == nil {
		t.Error("a file that is not a mapping was overwritten")
	}
}

func TestContextNudge(t *testing.T) {
	resetSetup(t)
	for _, c := range []struct {
		window int
		ollama bool
		goos   string
		want   string
	}{
		{0, true, "windows", ""},
		{8192, true, "windows", ""},
		{4096, true, "windows", "setx OLLAMA_CONTEXT_LENGTH 32768"},
		{4096, true, "darwin", "launchctl setenv OLLAMA_CONTEXT_LENGTH 32768"},
		{4096, true, "linux", "OLLAMA_CONTEXT_LENGTH=32768 ollama serve"},
		{4096, false, "windows", "in the server's settings"},
	} {
		setupWindow = func(context.Context, string, string, string) int { return c.window }
		setupGoos = func() string { return c.goos }
		var out strings.Builder
		contextNudge(context.Background(), &out, "http://x/v1", "", "m", c.ollama)
		if got := out.String(); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestFactTableLinesUp(t *testing.T) {
	var out strings.Builder
	printFactTable(&out, []hardware.Choice{
		{Label: "One", Facts: []hardware.Fact{{Name: "Coding", Value: "11 of 18 (11 s)"}, {Name: "RAM", Value: "2 GB"}}},
		{Label: "Two", Facts: []hardware.Fact{{Name: "Coding", Value: "Two"}, {Name: "RAM", Value: "Two"}}},
	})
	for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		if at := strings.Index(line, "Two"); at != 27 {
			t.Errorf("second column at %d in %q", at, line)
		}
	}
}

func TestSetupSaysWhenTheEnvironmentWins(t *testing.T) {
	resetSetup(t)
	agentSandbox(t, answer("OK"))
	t.Setenv("LT_MODEL", "from-the-environment")
	out := runSetupCaptured(t)
	setupServerCandidates = configuredCandidates
	setupDetectHardware = ramMachine
	setupIsTerminal = func() bool { return true }
	setupGoos = func() string { return "linux" }
	setupReader(t, "\n\n")
	if err := runSetup(setupCmd, nil); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, out.String())
	}
	if got := out.String(); !strings.Contains(got, "LT_MODEL") || strings.Contains(got, "Ready.") {
		t.Errorf("output = %s", got)
	}
}
