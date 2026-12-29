package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

// measuredAnswer is an answer that also reports completion tokens, which the
// speed stage needs to compute tokens per second.
func measuredAnswer(text string, completionTokens int) string {
	b, _ := json.Marshal(text)
	return `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(b) + `}}],"usage":{"prompt_tokens":8,"completion_tokens":` + strconv.Itoa(completionTokens) + `,"total_tokens":` + strconv.Itoa(8+completionTokens) + `}}`
}

// speedDelay slows the speed-measurement request in scripted servers. Some
// machines have clocks that tick coarser than a local HTTP round trip, which
// would make the measured elapsed time zero and the speed infinite.
const speedDelay = 30 * time.Millisecond

// scriptedServer behaves like agentSandbox's server, but slows the
// speed-measurement request so tokens per second stays finite. It returns the
// chat requests received and the lt folder under a fresh fake home.
func scriptedServer(t *testing.T, responses ...string) (*[]string, string) {
	t.Helper()
	bodies := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			if strings.HasSuffix(r.URL.Path, "/models") {
				_, _ = io.WriteString(w, `{"data":[{"id":"test-model","max_model_len":32768}]}`)
				return
			}
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, string(b))
		if len(*bodies) > len(responses) {
			t.Errorf("unexpected request %d", len(*bodies))
			http.Error(w, "{}", http.StatusBadRequest)
			return
		}
		if strings.Contains(string(b), "Write about 150 words") {
			time.Sleep(speedDelay)
		}
		_, _ = io.WriteString(w, responses[len(*bodies)-1])
	}))
	t.Cleanup(srv.Close)
	setupTestConfig(srv.URL)
	home := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	return bodies, filepath.Join(dir, "lt")
}

// isolatedHome points the user config dir at a fresh temp folder and moves the
// test into another empty folder, like agentSandbox does. It returns the lt
// folder under the fake home.
func isolatedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	return filepath.Join(dir, "lt")
}

func putProfiles(t *testing.T, configDir string, profiles map[string]models.Profile) string {
	t.Helper()
	data, err := json.Marshal(profiles)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "model-profiles.json")
	put(t, path, string(data))
	return path
}

func TestModelsCmdIsRegistered(t *testing.T) {
	for args, want := range map[string]*cobra.Command{
		"models":       modelsCmd,
		"models list":  modelsListCmd,
		"models probe": modelsProbeCmd,
	} {
		cmd, _, err := rootCmd.Find(strings.Fields(args))
		if err != nil {
			t.Errorf("lt %s: %v", args, err)
			continue
		}
		if cmd != want {
			t.Errorf("lt %s resolves to %q, want %q", args, cmd.Name(), want.Name())
		}
	}
}

func TestModelsCmdListRendersRegistryAndProfiles(t *testing.T) {
	_, configDir := agentSandbox(t)
	cfg.Models = []config.ModelEntry{
		{Name: "fast", Model: "qwen-fast", GPU: "card1", VRAMGB: 7, MaxParallel: 2},
		{Name: "remote", Model: "remote-model", BaseURL: "http://other:1234"},
	}
	yes, no := true, false
	profiles := map[string]models.Profile{
		models.ProfileKey(cfg.BaseURL, "test-model"): {
			Model: "test-model", BaseURL: cfg.BaseURL, ProbedAt: time.Now(),
			ContextWindow: 100000, ToolTries: 5, ToolOK: 5, Vision: &yes, TokensPerSecond: 96.34, MedianCallMs: 120,
		},
		models.ProfileKey(cfg.BaseURL, "qwen-fast"): {
			Model: "qwen-fast", BaseURL: cfg.BaseURL, ProbedAt: time.Now(),
			ContextWindow: 32768, ToolTries: 5, ToolOK: 3, Vision: &no, TokensPerSecond: 12.4, MedianCallMs: 300,
		},
	}
	putProfiles(t, configDir, profiles)

	var out strings.Builder
	modelsListCmd.SetOut(&out)
	t.Cleanup(func() { modelsListCmd.SetOut(nil) })
	if err := runModelsList(modelsListCmd, nil); err != nil {
		t.Fatal(err)
	}
	want := "name     model         gpu    vram  parallel  tools  vision  speed     context  server\n" +
		"default  test-model    -      -     1         5/5    yes     96 tok/s  100000   -\n" +
		"fast     qwen-fast     card1  7 GB  2         3/5    no      12 tok/s  32768    -\n" +
		"remote   remote-model  -      -     1         -      -       -         -        http://other:1234\n" +
		"\n" +
		"Run `lt models probe` to measure them.\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestModelsCmdListWithoutExtraModelsShowsExample(t *testing.T) {
	_, _ = agentSandbox(t)
	var out strings.Builder
	modelsListCmd.SetOut(&out)
	t.Cleanup(func() { modelsListCmd.SetOut(nil) })
	if err := runModelsList(modelsListCmd, nil); err != nil {
		t.Fatal(err)
	}
	want := "name     model       gpu  vram  parallel  tools  vision  speed  context\n" +
		"default  test-model  -    -     1         -      -       -      100000\n" +
		"\n" +
		"Run `lt models probe` to measure them.\n" +
		"\n" +
		"No extra models are declared. Add some to config.yaml:\n" +
		"\n" +
		"models:\n" +
		"  - name: fast\n" +
		"    model: qwen2.5:7b-instruct\n" +
		"    gpu: card1\n" +
		"    vram_gb: 8\n" +
		"    max_parallel: 2\n" +
		"gpus:\n" +
		"  - id: card1\n" +
		"    vram_gb: 8\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestModelsCmdListAllMeasuredSkipsHint(t *testing.T) {
	_, configDir := agentSandbox(t)
	cfg.Models = []config.ModelEntry{
		{Name: "fast", Model: "qwen-fast", GPU: "card1", VRAMGB: 7, MaxParallel: 2},
	}
	yes, no := true, false
	profiles := map[string]models.Profile{
		models.ProfileKey(cfg.BaseURL, "test-model"): {
			Model: "test-model", BaseURL: cfg.BaseURL, ProbedAt: time.Now(),
			ContextWindow: 100000, ToolTries: 5, ToolOK: 5, Vision: &yes, TokensPerSecond: 96.34,
		},
		models.ProfileKey(cfg.BaseURL, "qwen-fast"): {
			Model: "qwen-fast", BaseURL: cfg.BaseURL, ProbedAt: time.Now(),
			ContextWindow: 32768, ToolTries: 5, ToolOK: 3, Vision: &no, TokensPerSecond: 12.4,
		},
	}
	putProfiles(t, configDir, profiles)

	var out strings.Builder
	modelsListCmd.SetOut(&out)
	t.Cleanup(func() { modelsListCmd.SetOut(nil) })
	if err := runModelsList(modelsListCmd, nil); err != nil {
		t.Fatal(err)
	}
	want := "name     model       gpu    vram  parallel  tools  vision  speed     context\n" +
		"default  test-model  -      -     1         5/5    yes     96 tok/s  100000\n" +
		"fast     qwen-fast   card1  7 GB  2         3/5    no      12 tok/s  32768\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestModelsCmdListJSON(t *testing.T) {
	_, configDir := agentSandbox(t)
	t.Setenv("LT_MODELS_TEST_KEY", "super-secret-key")
	cfg.Models = []config.ModelEntry{
		{Name: "fast", Model: "qwen-fast", APIKeyEnv: "LT_MODELS_TEST_KEY"},
	}
	yes := true
	profiles := map[string]models.Profile{
		models.ProfileKey(cfg.BaseURL, "qwen-fast"): {
			Model:           "qwen-fast",
			BaseURL:         cfg.BaseURL,
			ProbedAt:        time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC),
			ContextWindow:   32768,
			ToolTries:       5,
			ToolOK:          4,
			Vision:          &yes,
			TokensPerSecond: 42.5,
		},
	}
	putProfiles(t, configDir, profiles)

	modelsJSON = true
	t.Cleanup(func() { modelsJSON = false })
	var out strings.Builder
	modelsListCmd.SetOut(&out)
	t.Cleanup(func() { modelsListCmd.SetOut(nil) })
	if err := runModelsList(modelsListCmd, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "super-secret-key") || strings.Contains(out.String(), "test-key") {
		t.Error("an API key leaked into --json output")
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out.String()), &rows); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, out.String())
	}
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2\n%s", len(rows), out.String())
	}
	def, fast := rows[0], rows[1]
	if def["name"] != "default" || def["model"] != "test-model" || def["base_url"] != cfg.BaseURL {
		t.Errorf("default row = %v", def)
	}
	if def["max_parallel"] != float64(1) || def["context_window"] != float64(100000) || def["vram_gb"] != float64(0) {
		t.Errorf("default row fields = %v", def)
	}
	if p, ok := def["profile"]; !ok || p != nil {
		t.Errorf("default profile = %v, want null", p)
	}
	if fast["name"] != "fast" || fast["model"] != "qwen-fast" || fast["base_url"] != cfg.BaseURL ||
		fast["gpu"] != "" || fast["good_for"] != "" {
		t.Errorf("fast row = %v", fast)
	}
	p, ok := fast["profile"].(map[string]any)
	if !ok {
		t.Fatalf("fast profile = %v, want an object", fast["profile"])
	}
	if p["tool_tries"] != float64(5) || p["tool_ok"] != float64(4) || p["vision"] != true ||
		p["tokens_per_second"] != float64(42.5) || p["context_window"] != float64(32768) {
		t.Errorf("fast profile = %v", p)
	}
	if _, ok := p["median_call_ms"]; ok {
		t.Error("median_call_ms must be omitted when unmeasured")
	}
}

func TestModelsCmdProbeMeasuresAndSaves(t *testing.T) {
	bodies, configDir := scriptedServer(t,
		measuredAnswer("OK", 5), measuredAnswer("The sea is deep.", 100),
		toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
		toolCall("get_weather", `{"city":"Tokyo","unit":"fahrenheit"}`),
		answer("red"),
		measuredAnswer("OK", 5), measuredAnswer("The sea is wide.", 100),
		toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
		toolCall("get_weather", `{"city":"Tokyo","unit":"fahrenheit"}`),
		answer("red"),
	)
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "qwen-fast", ContextWindow: 32768}}
	probeTries = 2
	t.Cleanup(func() { probeTries = 0 })

	var out, errOut strings.Builder
	modelsProbeCmd.SetOut(&out)
	modelsProbeCmd.SetErr(&errOut)
	t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })
	if err := runModelsProbe(modelsProbeCmd, nil); err != nil {
		t.Fatalf("runModelsProbe: %v\nstdout:\n%s\nstderr:\n%s", err, out.String(), errOut.String())
	}
	first := strings.Index(out.String(), "Probing default (test-model)...")
	second := strings.Index(out.String(), "Probing fast (qwen-fast)...")
	if first < 0 || second < 0 || first > second {
		t.Errorf("probing announcements wrong:\n%s", out.String())
	}
	if got := strings.Count(out.String(), "tok/s"); got != 2 {
		t.Errorf("speed cells = %d, want 2\n%s", got, out.String())
	}
	if got := strings.Count(out.String(), "2/2"); got != 2 {
		t.Errorf("tool cells = %d, want 2\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "100000") || !strings.Contains(out.String(), "32768") {
		t.Errorf("context windows missing:\n%s", out.String())
	}
	if errOut.String() != "speed\ntools\nvision\nspeed\ntools\nvision\n" {
		t.Errorf("stderr = %q", errOut.String())
	}
	if len(*bodies) != 10 {
		t.Errorf("%d requests, want 10 (two models: warmup, measure, 2 tool tries, vision)", len(*bodies))
	}
	saved, err := models.LoadProfiles(filepath.Join(configDir, "model-profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 2 {
		t.Fatalf("saved profiles = %d, want 2", len(saved))
	}
	def := saved[models.ProfileKey(cfg.BaseURL, "test-model")]
	if def.ToolTries != 2 || def.ToolOK != 2 || def.Vision == nil || !*def.Vision ||
		def.TokensPerSecond <= 0 || def.ContextWindow != 100000 {
		t.Errorf("default profile = %+v", def)
	}
	fast := saved[models.ProfileKey(cfg.BaseURL, "qwen-fast")]
	if fast.ToolTries != 2 || fast.ToolOK != 2 || fast.Vision == nil || !*fast.Vision ||
		fast.TokensPerSecond <= 0 || fast.ContextWindow != 32768 {
		t.Errorf("fast profile = %+v", fast)
	}
}

func TestModelsCmdProbeUnknownNameFailsBeforeProbing(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"))
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "qwen-fast"}}
	probeTries = 5
	t.Cleanup(func() { probeTries = 0 })
	var out, errOut strings.Builder
	modelsProbeCmd.SetOut(&out)
	modelsProbeCmd.SetErr(&errOut)
	t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })
	err := runModelsProbe(modelsProbeCmd, []string{"nope"})
	if err == nil || !strings.Contains(err.Error(), `unknown model "nope"`) {
		t.Fatalf("err = %v, want unknown model", err)
	}
	if len(*bodies) != 0 {
		t.Errorf("%d requests sent before the names were checked", len(*bodies))
	}
	if out.String() != "" {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

func TestModelsCmdProbeByNameIsCaseInsensitive(t *testing.T) {
	bodies, configDir := scriptedServer(t,
		measuredAnswer("OK", 5), measuredAnswer("sea", 100),
		toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
		answer("blue"),
	)
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "qwen-fast", ContextWindow: 32768}}
	probeTries = 1
	t.Cleanup(func() { probeTries = 0 })

	var out, errOut strings.Builder
	modelsProbeCmd.SetOut(&out)
	modelsProbeCmd.SetErr(&errOut)
	t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })
	if err := runModelsProbe(modelsProbeCmd, []string{"FAST"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Probing fast (qwen-fast)...") || strings.Contains(out.String(), "Probing default") {
		t.Errorf("stdout = %q", out.String())
	}
	if len(*bodies) != 4 {
		t.Errorf("%d requests, want 4 (one model: warmup, measure, 1 tool try, vision)", len(*bodies))
	}
	row := ""
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "fast") {
			row = l
		}
	}
	if !strings.Contains(row, "1/1") || !strings.Contains(row, "32768") || !regexp.MustCompile(`\bno\b`).MatchString(row) {
		t.Errorf("row = %q, want tools 1/1, context 32768, vision no", row)
	}
	saved, err := models.LoadProfiles(filepath.Join(configDir, "model-profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 {
		t.Fatalf("saved profiles = %d, want only fast", len(saved))
	}
	fast := saved[models.ProfileKey(cfg.BaseURL, "qwen-fast")]
	if fast.Vision == nil || *fast.Vision {
		t.Errorf("vision = %v, want no", fast.Vision)
	}
}

func TestModelsCmdProbeTriesBounds(t *testing.T) {
	probeTries = 0
	t.Cleanup(func() { probeTries = 0 })
	countToolRequests := func(bodies *[]string) int {
		n := 0
		for _, b := range *bodies {
			if strings.Contains(b, `"tools":[`) {
				n++
			}
		}
		return n
	}
	run := func(t *testing.T, bodies *[]string) error {
		var out, errOut strings.Builder
		modelsProbeCmd.SetOut(&out)
		modelsProbeCmd.SetErr(&errOut)
		t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })
		return runModelsProbe(modelsProbeCmd, nil)
	}

	t.Run("default is five", func(t *testing.T) {
		if got := modelsProbeCmd.Flags().Lookup("tries").DefValue; got != "5" {
			t.Fatalf("--tries default = %s, want 5", got)
		}
		probeTries = 5 // what cobra sets after parsing the default
		bodies, _ := scriptedServer(t,
			measuredAnswer("OK", 5), measuredAnswer("a", 10),
			toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
			toolCall("get_weather", `{"city":"Tokyo","unit":"fahrenheit"}`),
			toolCall("get_weather", `{"city":"Paris","unit":"celsius"}`),
			toolCall("get_weather", `{"city":"Cairo","unit":"fahrenheit"}`),
			toolCall("get_weather", `{"city":"Lima","unit":"celsius"}`),
			answer("red"),
		)
		if err := run(t, bodies); err != nil {
			t.Fatal(err)
		}
		if got := countToolRequests(bodies); got != 5 {
			t.Errorf("tool requests = %d, want 5", got)
		}
	})

	t.Run("one try", func(t *testing.T) {
		bodies, _ := scriptedServer(t,
			measuredAnswer("OK", 5), measuredAnswer("a", 10),
			toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
			answer("red"),
		)
		probeTries = 1
		if err := run(t, bodies); err != nil {
			t.Fatal(err)
		}
		if got := countToolRequests(bodies); got != 1 {
			t.Errorf("tool requests = %d, want 1", got)
		}
	})

	t.Run("out of range", func(t *testing.T) {
		for _, tries := range []int{0, -1, 21} {
			t.Run(strconv.Itoa(tries), func(t *testing.T) {
				bodies, _ := agentSandbox(t)
				probeTries = tries
				err := run(t, bodies)
				if err == nil || err.Error() != "--tries must be between 1 and 20" {
					t.Fatalf("err = %v", err)
				}
				if len(*bodies) != 0 {
					t.Errorf("%d requests sent for an invalid --tries", len(*bodies))
				}
			})
		}
	})
}

func TestModelsCmdProbeSilentModelIsNotSaved(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, `{"error":{"message":"down"}}`, http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	setupTestConfig(srv.URL)
	configDir := isolatedHome(t)
	probeTries = 5
	t.Cleanup(func() { probeTries = 0 })

	yes := true
	old := models.Profile{
		Model: "test-model", BaseURL: srv.URL, ProbedAt: time.Now().UTC().Truncate(time.Second),
		ContextWindow: 100000, ToolTries: 5, ToolOK: 5, Vision: &yes, TokensPerSecond: 96.34, MedianCallMs: 120,
	}
	path := putProfiles(t, configDir, map[string]models.Profile{
		models.ProfileKey(srv.URL, "test-model"): old,
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var out, errOut strings.Builder
	modelsProbeCmd.SetOut(&out)
	modelsProbeCmd.SetErr(&errOut)
	t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })
	err = runModelsProbe(modelsProbeCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "did not answer any request") || !strings.Contains(err.Error(), "default") {
		t.Fatalf("err = %v, want a failure naming the silent model", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the older good profile was rewritten")
	}
	if got := requests.Load(); got != 8 {
		t.Errorf("requests = %d, want 8 (warmup, measure, 5 tool tries, vision)", got)
	}
	if !strings.Contains(out.String(), "Probing default (test-model)...") {
		t.Errorf("stdout = %q", out.String())
	}
	wantStderr := "speed\n" +
		"tools\n" +
		"vision\n" +
		"warmup: API error (404): down\n" +
		"speed: API error (404): down\n" +
		"tool try 1: API error (404): down\n" +
		"tool try 2: API error (404): down\n" +
		"tool try 3: API error (404): down\n" +
		"tool try 4: API error (404): down\n" +
		"tool try 5: API error (404): down\n" +
		"vision: API error (404): down\n"
	if errOut.String() != wantStderr {
		t.Errorf("stderr = %q\nwant %q", errOut.String(), wantStderr)
	}
}

func TestModelsCmdProbeInterruptStopsAfterRunningRequest(t *testing.T) {
	responses := []string{
		measuredAnswer("OK", 5), measuredAnswer("a", 10),
		toolCall("get_weather", `{"city":"Oslo","unit":"celsius"}`),
		answer("red"),
		measuredAnswer("OK", 5), // fast's warmup; it answers only after the interrupt
	}
	blocked := make(chan struct{}, 1)
	release := make(chan struct{})
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i := int(n.Add(1))
		b, _ := io.ReadAll(req.Body)
		if i == 5 {
			select {
			case blocked <- struct{}{}:
			default:
			}
			<-release
		}
		if i > len(responses) {
			t.Errorf("request %d arrived after the interrupt", i)
			http.NotFound(w, req)
			return
		}
		if strings.Contains(string(b), "Write about 150 words") {
			time.Sleep(speedDelay)
		}
		_, _ = io.WriteString(w, responses[i-1])
	}))
	t.Cleanup(srv.Close)
	setupTestConfig(srv.URL)
	configDir := isolatedHome(t)
	cfg.Models = []config.ModelEntry{{Name: "fast", Model: "qwen-fast", ContextWindow: 32768}}
	probeTries = 1
	t.Cleanup(func() { probeTries = 0 })

	ctx, cancel := context.WithCancel(context.Background())
	orig := probeContext
	probeContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	t.Cleanup(func() { probeContext = orig })

	var out, errOut strings.Builder
	modelsProbeCmd.SetOut(&out)
	modelsProbeCmd.SetErr(&errOut)
	t.Cleanup(func() { modelsProbeCmd.SetOut(nil); modelsProbeCmd.SetErr(nil) })

	done := make(chan error, 1)
	go func() { done <- runModelsProbe(modelsProbeCmd, nil) }()

	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("the second model never started its probe")
	}
	cancel()
	close(release)
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("err = %v, want interrupted", err)
	}
	saved, lerr := models.LoadProfiles(filepath.Join(configDir, "model-profiles.json"))
	if lerr != nil {
		t.Fatal(lerr)
	}
	if _, ok := saved[models.ProfileKey(cfg.BaseURL, "test-model")]; !ok {
		t.Error("the finished first profile was not saved")
	}
	if _, ok := saved[models.ProfileKey(cfg.BaseURL, "qwen-fast")]; ok {
		t.Error("the interrupted profile must not be saved")
	}
	if !strings.Contains(out.String(), "Probing default (test-model)...") || !strings.Contains(out.String(), "Probing fast (qwen-fast)...") {
		t.Errorf("stdout = %q", out.String())
	}
	wantStderr := "speed\ntools\nvision\nspeed\nprobe stopped: context canceled\n"
	if errOut.String() != wantStderr {
		t.Errorf("stderr = %q\nwant %q", errOut.String(), wantStderr)
	}
}
