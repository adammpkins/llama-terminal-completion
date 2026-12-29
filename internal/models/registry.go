package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

// namePattern is what a model name may look like.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// userConfigDirFunc returns the user's configuration directory; tests replace it.
var userConfigDirFunc = os.UserConfigDir

// profilesMu serializes SaveProfile calls within this process.
var profilesMu sync.Mutex

// Registry is the set of models work can be pinned to: the config's main
// model plus every declared entry, with every default filled in.
type Registry struct {
	def     Target
	entries []Target
	byName  map[string]int // lower-cased name -> index into entries
}

// New builds the registry from the config. getenv is os.Getenv in
// production; pass a stub in tests.
func New(cfg *config.Config, getenv func(string) string) (*Registry, error) {
	mainURL := trimSlashes(cfg.BaseURL)
	r := &Registry{
		def: Target{
			Name:          "default",
			Model:         cfg.Model,
			BaseURL:       mainURL,
			APIKey:        cfg.APIKey,
			ContextWindow: cfg.ContextWindow,
			MaxParallel:   1,
		},
		byName: make(map[string]int),
	}
	for i, e := range cfg.Models {
		t, err := buildTarget(i, e, cfg, mainURL, getenv)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(t.Name)
		if _, ok := r.byName[key]; ok {
			return nil, fmt.Errorf("model entry %q: duplicate name", t.Name)
		}
		r.byName[key] = len(r.entries)
		r.entries = append(r.entries, t)
	}
	return r, nil
}

// buildTarget validates one config entry and fills in its defaults.
func buildTarget(i int, e config.ModelEntry, cfg *config.Config, mainURL string, getenv func(string) string) (Target, error) {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return Target{}, fmt.Errorf("model entry %d: name is required", i)
	}
	if !namePattern.MatchString(name) {
		return Target{}, fmt.Errorf("model entry %q: invalid name", name)
	}
	if strings.EqualFold(name, "default") {
		return Target{}, fmt.Errorf("model entry %q: name is reserved", name)
	}
	if strings.TrimSpace(e.Model) == "" {
		return Target{}, fmt.Errorf("model entry %q: model is required", name)
	}
	if e.VRAMGB < 0 {
		return Target{}, fmt.Errorf("model entry %q: vram_gb must not be negative", name)
	}
	if e.MaxParallel < 0 {
		return Target{}, fmt.Errorf("model entry %q: max_parallel must not be negative", name)
	}
	if e.ContextWindow < 0 {
		return Target{}, fmt.Errorf("model entry %q: context_window must not be negative", name)
	}

	baseURL := e.BaseURL
	if baseURL == "" {
		baseURL = mainURL
	}
	baseURL = trimSlashes(baseURL)

	var apiKey string
	switch {
	case e.APIKeyEnv != "":
		apiKey = getenv(e.APIKeyEnv)
		if apiKey == "" {
			return Target{}, fmt.Errorf("model entry %q: environment variable %s is empty or unset", name, e.APIKeyEnv)
		}
	case baseURL == mainURL:
		apiKey = cfg.APIKey
	}

	maxParallel := e.MaxParallel
	if maxParallel == 0 {
		maxParallel = 1
	}
	return Target{
		Name:          name,
		Model:         e.Model,
		BaseURL:       baseURL,
		APIKey:        apiKey,
		GPU:           e.GPU,
		VRAMGB:        e.VRAMGB,
		MaxParallel:   maxParallel,
		ContextWindow: e.ContextWindow,
		GoodFor:       e.GoodFor,
	}, nil
}

// Get returns the target with the given name, ignoring case. An empty name
// returns the default target.
func (r *Registry) Get(name string) (Target, error) {
	if name == "" || strings.EqualFold(name, "default") {
		return r.def, nil
	}
	if i, ok := r.byName[strings.ToLower(name)]; ok {
		return r.entries[i], nil
	}
	return Target{}, fmt.Errorf("unknown model %q; known models: %s", name, strings.Join(r.Names(), ", "))
}

// Default returns the main model of the config.
func (r *Registry) Default() Target { return r.def }

// List returns every target: the default first, then the declared entries in
// declaration order.
func (r *Registry) List() []Target {
	out := make([]Target, 0, len(r.entries)+1)
	out = append(out, r.def)
	return append(out, r.entries...)
}

// Names returns the names of List(), in the same order.
func (r *Registry) Names() []string {
	targets := r.List()
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = t.Name
	}
	return names
}

// ProfilesPath returns where probe results are stored:
// <user config dir>/lt/model-profiles.json.
func ProfilesPath() (string, error) {
	dir, err := userConfigDirFunc()
	if err != nil {
		return "", fmt.Errorf("finding the user config dir: %w", err)
	}
	return filepath.Join(dir, "lt", "model-profiles.json"), nil
}

// LoadProfiles reads the probe results stored at path, keyed by
// ProfileKey. A missing file yields an empty map; a file that is not valid
// JSON is an error.
func LoadProfiles(path string) (map[string]Profile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Profile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	profiles := map[string]Profile{}
	if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return profiles, nil
}

// SaveProfile stores p in the JSON object at path, replacing any profile
// with the same base URL and model, and writes it atomically. Concurrent
// calls within one process are safe. A file that cannot be parsed is left
// untouched.
func SaveProfile(path string, p Profile) error {
	profilesMu.Lock()
	defer profilesMu.Unlock()

	profiles, err := LoadProfiles(path)
	if err != nil {
		return err
	}
	profiles[ProfileKey(p.BaseURL, p.Model)] = p

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".model-profiles-*.json.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once the rename succeeds

	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		if cerr := tmp.Close(); cerr != nil {
			return fmt.Errorf("closing %s: %w", tmpName, cerr)
		}
		return fmt.Errorf("encoding profiles: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			return fmt.Errorf("closing %s: %w", tmpName, cerr)
		}
		return fmt.Errorf("writing %s: %w", tmpName, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			return fmt.Errorf("closing %s: %w", tmpName, cerr)
		}
		return fmt.Errorf("setting permissions on %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows refuses to rename over an existing file.
		if rmErr := os.Remove(path); rmErr == nil {
			err = os.Rename(tmpName, path)
		}
		if err != nil {
			return fmt.Errorf("replacing %s: %w", path, err)
		}
	}
	return nil
}

// ProfileKey is the map key for a profile: the trimmed base URL, a space,
// and the model ID.
func ProfileKey(baseURL, model string) string {
	return strings.TrimSpace(baseURL) + " " + model
}

// trimSlashes removes trailing slashes from a base URL.
func trimSlashes(url string) string {
	return strings.TrimRight(url, "/")
}
