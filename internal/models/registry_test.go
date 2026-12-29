package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{
		BaseURL:       "http://main.example/v1/",
		APIKey:        "main-key",
		Model:         "main-model",
		ContextWindow: 4096,
	}
}

func mustNew(t *testing.T, cfg *config.Config, getenv func(string) string) *Registry {
	t.Helper()
	r, err := New(cfg, getenv)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r
}

func TestNewRegistryBuildsTargets(t *testing.T) {
	cfg := testConfig()
	cfg.Models = []config.ModelEntry{
		{Name: " fast ", Model: "small"},
		{Name: "Big", Model: "big", BaseURL: "http://other.example/v1///", MaxParallel: 3,
			GPU: "gpu1", VRAMGB: 8, ContextWindow: 131072, GoodFor: "long docs"},
	}
	r := mustNew(t, cfg, os.Getenv)

	wantDef := Target{
		Name:          "default",
		Model:         "main-model",
		BaseURL:       "http://main.example/v1",
		APIKey:        "main-key",
		ContextWindow: 4096,
		MaxParallel:   1,
	}
	if def := r.Default(); def != wantDef {
		t.Fatalf("Default() = %+v, want %+v", def, wantDef)
	}

	want := []Target{
		wantDef,
		{Name: "fast", Model: "small", BaseURL: "http://main.example/v1", APIKey: "main-key", MaxParallel: 1},
		{Name: "Big", Model: "big", BaseURL: "http://other.example/v1", GPU: "gpu1",
			VRAMGB: 8, MaxParallel: 3, ContextWindow: 131072, GoodFor: "long docs"},
	}
	if got := r.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("List() =\n%+v\nwant\n%+v", got, want)
	}
	if got := r.Names(); !reflect.DeepEqual(got, []string{"default", "fast", "Big"}) {
		t.Fatalf("Names() = %v", got)
	}

	got, err := r.Get("FAST")
	if err != nil {
		t.Fatalf("Get(FAST): %v", err)
	}
	if got.Name != "fast" || got.Model != "small" || got.BaseURL != "http://main.example/v1" {
		t.Fatalf("Get(FAST) = %+v", got)
	}
}

func TestNewRegistryRejectsBadEntries(t *testing.T) {
	cases := []struct {
		desc    string
		entries []config.ModelEntry
		want    string
	}{
		{"blank name", []config.ModelEntry{{Name: "   ", Model: "m"}}, "name is required"},
		{"name starts with dot", []config.ModelEntry{{Name: ".fast", Model: "m"}}, `.fast`},
		{"name with space", []config.ModelEntry{{Name: "fa st", Model: "m"}}, `fa st`},
		{"reserved name", []config.ModelEntry{{Name: "default", Model: "m"}}, "reserved"},
		{"reserved name upper case", []config.ModelEntry{{Name: "DEFAULT", Model: "m"}}, "reserved"},
		{"duplicate name", []config.ModelEntry{{Name: "fast", Model: "a"}, {Name: "Fast", Model: "b"}}, "duplicate"},
		{"missing model", []config.ModelEntry{{Name: "fast", Model: "  "}}, "model is required"},
		{"negative vram_gb", []config.ModelEntry{{Name: "fast", Model: "m", VRAMGB: -1}}, "vram_gb"},
		{"negative max_parallel", []config.ModelEntry{{Name: "fast", Model: "m", MaxParallel: -2}}, "max_parallel"},
		{"negative context_window", []config.ModelEntry{{Name: "fast", Model: "m", ContextWindow: -3}}, "context_window"},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			cfg := testConfig()
			cfg.Models = tc.entries
			_, err := New(cfg, os.Getenv)
			if err == nil {
				t.Fatalf("New succeeded, want an error naming the entry")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestNewRegistryAPIKeys(t *testing.T) {
	t.Run("api_key_env wins", func(t *testing.T) {
		cfg := testConfig()
		cfg.Models = []config.ModelEntry{
			{Name: "env", Model: "m", BaseURL: "http://other.example/v1", APIKeyEnv: "LT_OTHER_KEY"},
		}
		r := mustNew(t, cfg, func(k string) string {
			if k != "LT_OTHER_KEY" {
				t.Fatalf("getenv called with %q", k)
			}
			return "env-key"
		})
		got, err := r.Get("env")
		if err != nil {
			t.Fatalf("Get(env): %v", err)
		}
		if got.APIKey != "env-key" {
			t.Fatalf("APIKey = %q, want %q", got.APIKey, "env-key")
		}
	})

	t.Run("empty env value errors naming the variable", func(t *testing.T) {
		cfg := testConfig()
		cfg.Models = []config.ModelEntry{
			{Name: "env", Model: "m", APIKeyEnv: "LT_OTHER_KEY"},
		}
		_, err := New(cfg, func(string) string { return "" })
		if err == nil {
			t.Fatal("New succeeded, want an error for the empty variable")
		}
		if !strings.Contains(err.Error(), "LT_OTHER_KEY") {
			t.Fatalf("error %q does not name the variable", err)
		}
	})

	t.Run("same base url gets the main key", func(t *testing.T) {
		cfg := testConfig()
		cfg.Models = []config.ModelEntry{
			{Name: "same", Model: "m", BaseURL: "http://main.example/v1"},
		}
		r := mustNew(t, cfg, func(string) string { t.Fatal("getenv must not be called"); return "" })
		got, err := r.Get("same")
		if err != nil {
			t.Fatalf("Get(same): %v", err)
		}
		if got.APIKey != "main-key" {
			t.Fatalf("APIKey = %q, want %q", got.APIKey, "main-key")
		}
	})

	t.Run("other base url gets no key", func(t *testing.T) {
		cfg := testConfig()
		cfg.Models = []config.ModelEntry{
			{Name: "other", Model: "m", BaseURL: "http://other.example/v1/"},
		}
		r := mustNew(t, cfg, func(string) string { t.Fatal("getenv must not be called"); return "" })
		got, err := r.Get("other")
		if err != nil {
			t.Fatalf("Get(other): %v", err)
		}
		if got.APIKey != "" {
			t.Fatalf("APIKey = %q, want empty", got.APIKey)
		}
	})
}

func TestNewRegistryGet(t *testing.T) {
	cfg := testConfig()
	cfg.Models = []config.ModelEntry{
		{Name: "fast", Model: "small"},
		{Name: "big", Model: "big"},
	}
	r := mustNew(t, cfg, os.Getenv)

	def, err := r.Get("")
	if err != nil {
		t.Fatalf("Get(\"\"): %v", err)
	}
	if def != r.Default() {
		t.Fatalf("Get(\"\") = %+v, want Default() %+v", def, r.Default())
	}

	d2, err := r.Get("DeFaUlT")
	if err != nil {
		t.Fatalf("Get(DeFaUlT): %v", err)
	}
	if d2 != r.Default() {
		t.Fatalf("Get(DeFaUlT) = %+v, want Default() %+v", d2, r.Default())
	}

	_, err = r.Get("nope")
	if err == nil {
		t.Fatal("Get(nope) succeeded, want an error listing the known names")
	}
	want := "unknown model \"nope\"; known models: default, fast, big"
	if err.Error() != want {
		t.Fatalf("error %q, want %q", err, want)
	}
}

func TestNewRegistryProfilesPath(t *testing.T) {
	dir := t.TempDir()
	old := userConfigDirFunc
	t.Cleanup(func() { userConfigDirFunc = old })

	userConfigDirFunc = func() (string, error) { return dir, nil }
	got, err := ProfilesPath()
	if err != nil {
		t.Fatalf("ProfilesPath: %v", err)
	}
	want := filepath.Join(dir, "lt", "model-profiles.json")
	if got != want {
		t.Fatalf("ProfilesPath() = %q, want %q", got, want)
	}

	userConfigDirFunc = func() (string, error) { return "", errors.New("no config dir") }
	if _, err := ProfilesPath(); err == nil {
		t.Fatal("ProfilesPath succeeded, want an error")
	}
}

func TestNewRegistryLoadProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-profiles.json")

	missing, err := LoadProfiles(path)
	if err != nil {
		t.Fatalf("LoadProfiles on missing file: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("LoadProfiles on missing file = %v, want empty map", missing)
	}

	p1 := Profile{
		Model:           "small",
		BaseURL:         "http://a.example/v1",
		ProbedAt:        time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		ContextWindow:   8192,
		TokensPerSecond: 42.5,
	}
	p2 := Profile{
		Model:    "big",
		BaseURL:  "http://b.example/v1",
		ProbedAt: time.Date(2026, 12, 29, 11, 30, 0, 0, time.UTC),
	}
	data, err := json.Marshal(map[string]Profile{
		ProfileKey(p1.BaseURL, p1.Model): p1,
		ProfileKey(p2.BaseURL, p2.Model): p2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := LoadProfiles(path)
	if err != nil {
		t.Fatalf("LoadProfiles: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("LoadProfiles returned %d profiles, want 2", len(got))
	}
	if g := got[ProfileKey(p1.BaseURL, p1.Model)]; g.Model != p1.Model || g.ContextWindow != 8192 ||
		g.TokensPerSecond != 42.5 || !g.ProbedAt.Equal(p1.ProbedAt) {
		t.Fatalf("profile 1 = %+v", g)
	}
	if g := got[ProfileKey(p2.BaseURL, p2.Model)]; g.Model != p2.Model || !g.ProbedAt.Equal(p2.ProbedAt) {
		t.Fatalf("profile 2 = %+v", g)
	}

	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfiles(path); err == nil {
		t.Fatal("LoadProfiles on a broken file succeeded, want an error")
	}
}

func TestNewRegistrySaveProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-profiles.json")

	p1 := Profile{Model: "small", BaseURL: "http://a.example/v1", ProbedAt: time.Unix(1767000000, 0).UTC(), ContextWindow: 8192}
	p2 := Profile{Model: "big", BaseURL: "http://b.example/v1", ProbedAt: time.Unix(1767000001, 0).UTC()}

	if err := SaveProfile(path, p1); err != nil {
		t.Fatalf("SaveProfile p1: %v", err)
	}
	if err := SaveProfile(path, p2); err != nil {
		t.Fatalf("SaveProfile p2: %v", err)
	}

	got, err := LoadProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("saved %d profiles, want 2", len(got))
	}
	if g := got[ProfileKey(p1.BaseURL, p1.Model)]; !reflect.DeepEqual(g, p1) {
		t.Fatalf("p1 round trip = %+v, want %+v", g, p1)
	}
	if g := got[ProfileKey(p2.BaseURL, p2.Model)]; !reflect.DeepEqual(g, p2) {
		t.Fatalf("p2 round trip = %+v, want %+v", g, p2)
	}

	// Saving the same key again replaces it instead of duplicating it.
	p1b := p1
	p1b.ContextWindow = 16384
	if err := SaveProfile(path, p1b); err != nil {
		t.Fatalf("SaveProfile p1b: %v", err)
	}
	got, err = LoadProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("after re-save, %d profiles, want 2", len(got))
	}
	if g := got[ProfileKey(p1.BaseURL, p1.Model)]; !reflect.DeepEqual(g, p1b) {
		t.Fatalf("re-saved p1 = %+v, want %+v", g, p1b)
	}
}

func TestNewRegistrySaveProfileKeepsBrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-profiles.json")
	broken := []byte("{ not json")
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	err := SaveProfile(path, Profile{Model: "m", BaseURL: "http://a.example/v1"})
	if err == nil {
		t.Fatal("SaveProfile on a broken file succeeded, want an error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, broken) {
		t.Fatalf("broken file was overwritten: %s", data)
	}
}

func TestNewRegistrySaveProfileConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-profiles.json")
	const n = 8

	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := Profile{Model: fmt.Sprintf("m%d", i), BaseURL: "http://a.example/v1"}
			errs <- SaveProfile(path, p)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent SaveProfile: %v", err)
		}
	}

	got, err := LoadProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("saved %d profiles, want %d", len(got), n)
	}
	for i := 0; i < n; i++ {
		key := ProfileKey("http://a.example/v1", fmt.Sprintf("m%d", i))
		if _, ok := got[key]; !ok {
			t.Fatalf("missing profile %q", key)
		}
	}
}

func TestNewRegistryProfileKey(t *testing.T) {
	if got := ProfileKey("  http://a.example/v1  ", "small"); got != "http://a.example/v1 small" {
		t.Fatalf("ProfileKey = %q, want %q", got, "http://a.example/v1 small")
	}
	if got := ProfileKey("http://a.example/v1/", "small"); got != "http://a.example/v1/ small" {
		t.Fatalf("ProfileKey = %q, want %q", got, "http://a.example/v1/ small")
	}
}

func TestNewRegistryEdges(t *testing.T) {
	cfg := testConfig()
	cfg.Models = []config.ModelEntry{{Name: "fa$st", Model: "m"}}
	if _, err := New(cfg, os.Getenv); err == nil || !strings.Contains(err.Error(), "fa$st") {
		t.Fatalf("want error naming fa$st, got %v", err)
	}

	cfg = testConfig()
	cfg.Models = []config.ModelEntry{{Name: "a.b-c_1", Model: "m"}}
	r := mustNew(t, cfg, os.Getenv)
	if got, _ := r.Get("A.B-C_1"); got.Name != "a.b-c_1" {
		t.Fatalf("Get(A.B-C_1) = %+v", got)
	}

	r0 := mustNew(t, testConfig(), os.Getenv)
	if _, err := r0.Get("ghost"); err.Error() != `unknown model "ghost"; known models: default` {
		t.Fatalf("error = %q", err)
	}

	cfg = testConfig()
	cfg.Models = []config.ModelEntry{{Name: "envsame", Model: "m", BaseURL: "http://main.example/v1", APIKeyEnv: "LT_X"}}
	r2 := mustNew(t, cfg, func(string) string { return "env-key" })
	if got, _ := r2.Get("envsame"); got.APIKey != "env-key" {
		t.Fatalf("APIKey = %q, want env-key", got.APIKey)
	}

	cfg = testConfig()
	cfg.Models = []config.ModelEntry{{Name: "envempty", Model: "m", APIKeyEnv: "LT_X"}}
	r3 := mustNew(t, cfg, func(string) string { return "env-key" })
	if got, _ := r3.Get("envempty"); got.APIKey != "env-key" || got.BaseURL != "http://main.example/v1" {
		t.Fatalf("Get(envempty) = %+v", got)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "deep", "nested", "profiles.json")
	if err := SaveProfile(path, Profile{Model: "m", BaseURL: "http://a.example/v1"}); err != nil {
		t.Fatalf("SaveProfile nested: %v", err)
	}
	if _, err := LoadProfiles(path); err != nil {
		t.Fatalf("LoadProfiles nested: %v", err)
	}

	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfiles(emptyPath); err == nil {
		t.Fatal("LoadProfiles on a zero-byte file succeeded, want an error")
	}

	cfg = testConfig()
	cfg.Models = []config.ModelEntry{{Name: "z", Model: "m"}}
	r4 := mustNew(t, cfg, os.Getenv)
	if got, _ := r4.Get("z"); got.MaxParallel != 1 || got.ContextWindow != 0 {
		t.Fatalf("Get(z) = %+v", got)
	}
}
