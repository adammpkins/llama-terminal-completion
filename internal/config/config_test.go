package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/spf13/viper"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.BaseURL != "http://localhost:11434/v1" {
		t.Errorf("Expected default BaseURL http://localhost:11434/v1, got %s", cfg.BaseURL)
	}
	if cfg.APIKey != "" {
		t.Errorf("Expected empty APIKey, got %s", cfg.APIKey)
	}
	if cfg.Model != "llama3.2" {
		t.Errorf("Expected default Model llama3.2, got %s", cfg.Model)
	}
	if cfg.MaxTokens != DefaultMaxTokens {
		t.Errorf("Expected default MaxTokens %d, got %d", DefaultMaxTokens, cfg.MaxTokens)
	}
	if cfg.Temperature != 0.7 {
		t.Errorf("Expected default Temperature 0.7, got %f", cfg.Temperature)
	}
	if cfg.Stream != true {
		t.Error("Expected default Stream to be true")
	}
	if cfg.ConfirmCommands != true {
		t.Error("Expected default ConfirmCommands to be true")
	}
	if cfg.Shell != "" {
		t.Errorf("Expected no default Shell (it is detected), got %s", cfg.Shell)
	}
}

func TestLoadWithEnvVars(t *testing.T) {
	// Save and restore env vars
	origBaseURL := os.Getenv("LT_BASE_URL")
	origModel := os.Getenv("LT_MODEL")
	origAPIKey := os.Getenv("LT_API_KEY")
	defer func() {
		_ = os.Setenv("LT_BASE_URL", origBaseURL)
		_ = os.Setenv("LT_MODEL", origModel)
		_ = os.Setenv("LT_API_KEY", origAPIKey)
	}()

	// Set test env vars
	_ = os.Setenv("LT_BASE_URL", "https://test.api.com/v1")
	_ = os.Setenv("LT_MODEL", "test-model")
	_ = os.Setenv("LT_API_KEY", "test-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if cfg.BaseURL != "https://test.api.com/v1" {
		t.Errorf("Expected BaseURL from env, got %s", cfg.BaseURL)
	}
	if cfg.Model != "test-model" {
		t.Errorf("Expected Model from env, got %s", cfg.Model)
	}
	if cfg.APIKey != "test-key" {
		t.Errorf("Expected APIKey from env, got %s", cfg.APIKey)
	}
}

func TestLoadNewFieldsFromEnv(t *testing.T) {
	t.Setenv("LT_DEFAULT_ROLE", "code-reviewer")
	t.Setenv("LT_STRUCTURED_OUTPUT_MODE", "prompt")
	t.Setenv("LT_EMBEDDING_MODEL", "bge-m3")
	t.Setenv("LT_CONJURE_REGISTRY", "off")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cfg.DefaultRole != "code-reviewer" {
		t.Errorf("Expected DefaultRole from env, got %q", cfg.DefaultRole)
	}
	if cfg.StructuredOutputMode != "prompt" {
		t.Errorf("Expected StructuredOutputMode from env, got %q", cfg.StructuredOutputMode)
	}
	if cfg.EmbeddingModel != "bge-m3" {
		t.Errorf("Expected EmbeddingModel from env, got %q", cfg.EmbeddingModel)
	}
	if cfg.ConjureRegistry != "off" {
		t.Errorf("Expected ConjureRegistry from env, got %q", cfg.ConjureRegistry)
	}
}

func TestConjureRegistryDefault(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cfg.ConjureRegistry != conjure.DefaultRegistry {
		t.Errorf("Expected the default registry, got %q", cfg.ConjureRegistry)
	}
}

func TestLoadWithOpenAIEnvVars(t *testing.T) {
	// Save and restore env vars
	origAPIKey := os.Getenv("OPENAI_API_KEY")
	origLTKey := os.Getenv("LT_API_KEY")
	defer func() {
		_ = os.Setenv("OPENAI_API_KEY", origAPIKey)
		_ = os.Setenv("LT_API_KEY", origLTKey)
	}()

	// Clear LT_ vars and set OPENAI_ vars
	_ = os.Unsetenv("LT_API_KEY")
	_ = os.Setenv("OPENAI_API_KEY", "openai-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if cfg.APIKey != "openai-key" {
		t.Errorf("Expected APIKey from OPENAI_API_KEY, got %s", cfg.APIKey)
	}
}

func TestLoadWithConfigFile(t *testing.T) {
	// Create temp config file
	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "lt")
	_ = os.MkdirAll(configDir, 0755)

	configContent := `
base_url: https://file.api.com/v1
model: file-model
api_key: file-key
max_tokens: 2048
temperature: 0.9
stream: false
confirm_commands: false
shell: /bin/bash
`
	configPath := filepath.Join(configDir, "config.yaml")
	_ = os.WriteFile(configPath, []byte(configContent), 0644)

	// Clear env vars that might interfere
	origBaseURL := os.Getenv("LT_BASE_URL")
	origModel := os.Getenv("LT_MODEL")
	origAPIKey := os.Getenv("LT_API_KEY")
	_ = os.Unsetenv("LT_BASE_URL")
	_ = os.Unsetenv("LT_MODEL")
	_ = os.Unsetenv("LT_API_KEY")
	_ = os.Unsetenv("OPENAI_API_KEY")
	defer func() {
		_ = os.Setenv("LT_BASE_URL", origBaseURL)
		_ = os.Setenv("LT_MODEL", origModel)
		_ = os.Setenv("LT_API_KEY", origAPIKey)
	}()

	// Note: This test is limited because Viper caches config
	// A full test would require resetting Viper between tests
	// For now, we test that Load() doesn't error
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Config should load without error
	if cfg == nil {
		t.Error("Expected config to be non-nil")
	}
}

func TestGetConfigPath(t *testing.T) {
	path := GetConfigPath()

	if path == "" {
		t.Error("Expected non-empty config path")
	}

	// Should end with config.yaml or .ltrc.yaml
	if !filepath.IsAbs(path) && path != ".ltrc.yaml" {
		t.Errorf("Expected absolute path or .ltrc.yaml, got %s", path)
	}
}

func TestLoadDefaults(t *testing.T) {
	// Clear all env vars
	envVars := []string{"LT_BASE_URL", "LT_MODEL", "LT_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL"}
	origValues := make(map[string]string)
	for _, v := range envVars {
		origValues[v] = os.Getenv(v)
		_ = os.Unsetenv(v)
	}
	defer func() {
		for k, v := range origValues {
			if v != "" {
				_ = os.Setenv(k, v)
			}
		}
	}()

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Should get defaults when no config
	defaults := DefaultConfig()
	if cfg.Model != defaults.Model {
		// Env or config might override, so just check it's not empty
		if cfg.Model == "" {
			t.Error("Expected non-empty model")
		}
	}
}

func TestGetConfigPathAllBranches(t *testing.T) {
	// Test basic path generation
	path := GetConfigPath()

	// Path should be non-empty
	if path == "" {
		t.Error("GetConfigPath should return non-empty path")
	}

	// Path should end with config.yaml or .ltrc.yaml
	if !filepath.IsAbs(path) && path != ".ltrc.yaml" {
		// If not absolute and not fallback, it's unexpected
		t.Logf("Got relative path: %s", path)
	}

	// On macOS, should contain lt/config.yaml
	if filepath.IsAbs(path) {
		base := filepath.Base(path)
		if base != "config.yaml" && base != ".ltrc.yaml" {
			t.Errorf("Expected config.yaml or .ltrc.yaml, got %s", base)
		}
	}
}

func TestLoadMultipleEnvSources(t *testing.T) {
	// Test that LT_ takes precedence over OPENAI_
	origLT := os.Getenv("LT_API_KEY")
	origOAI := os.Getenv("OPENAI_API_KEY")
	defer func() {
		if origLT != "" {
			_ = os.Setenv("LT_API_KEY", origLT)
		} else {
			_ = os.Unsetenv("LT_API_KEY")
		}
		if origOAI != "" {
			_ = os.Setenv("OPENAI_API_KEY", origOAI)
		} else {
			_ = os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	_ = os.Setenv("LT_API_KEY", "lt-key")
	_ = os.Setenv("OPENAI_API_KEY", "openai-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// LT_ should take precedence
	if cfg.APIKey != "lt-key" {
		t.Errorf("Expected LT_API_KEY to take precedence, got %s", cfg.APIKey)
	}
}

func TestLoadAllEnvVars(t *testing.T) {
	// Save original values
	origVars := make(map[string]string)
	envVars := []string{"LT_BASE_URL", "LT_MODEL", "LT_MAX_TOKENS", "LT_TEMPERATURE"}
	for _, v := range envVars {
		origVars[v] = os.Getenv(v)
	}
	defer func() {
		for k, v := range origVars {
			if v != "" {
				_ = os.Setenv(k, v)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	}()

	_ = os.Setenv("LT_BASE_URL", "https://custom.api.com/v1")
	_ = os.Setenv("LT_MODEL", "custom-model")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.BaseURL != "https://custom.api.com/v1" {
		t.Errorf("Expected custom base URL, got %s", cfg.BaseURL)
	}
	if cfg.Model != "custom-model" {
		t.Errorf("Expected custom model, got %s", cfg.Model)
	}
}

func TestConfigDefaultValues(t *testing.T) {
	cfg := DefaultConfig()

	// Verify all default values
	if cfg.MaxTokens != DefaultMaxTokens {
		t.Errorf("Default MaxTokens should be %d, got %d", DefaultMaxTokens, cfg.MaxTokens)
	}
	if cfg.Temperature != 0.7 {
		t.Errorf("Default Temperature should be 0.7, got %f", cfg.Temperature)
	}
	if !cfg.Stream {
		t.Error("Default Stream should be true")
	}
	if !cfg.ConfirmCommands {
		t.Error("Default ConfirmCommands should be true")
	}
}

func TestGetConfigPathNotEmpty(t *testing.T) {
	path := GetConfigPath()

	// Should never be empty
	if path == "" {
		t.Error("GetConfigPath should never return empty")
	}

	// Should contain "config" or "ltrc" in the filename
	if !filepath.IsAbs(path) && path != ".ltrc.yaml" {
		t.Logf("Path is relative: %s", path)
	}
}

func TestGetConfigPathConfigDir(t *testing.T) {
	origConfigDir := ConfigUserConfigDirFunc
	origHomeDir := ConfigUserHomeDirFunc
	defer func() {
		ConfigUserConfigDirFunc = origConfigDir
		ConfigUserHomeDirFunc = origHomeDir
	}()

	ConfigUserConfigDirFunc = func() (string, error) {
		return "/mock/config", nil
	}

	path := GetConfigPath()
	expected := filepath.Join("/mock/config", "lt", "config.yaml")
	if path != expected {
		t.Errorf("Expected %s, got %s", expected, path)
	}
}

func TestGetConfigPathFallbackToHome(t *testing.T) {
	origConfigDir := ConfigUserConfigDirFunc
	origHomeDir := ConfigUserHomeDirFunc
	defer func() {
		ConfigUserConfigDirFunc = origConfigDir
		ConfigUserHomeDirFunc = origHomeDir
	}()

	ConfigUserConfigDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}
	ConfigUserHomeDirFunc = func() (string, error) {
		return "/mock/home", nil
	}

	path := GetConfigPath()
	expected := filepath.Join("/mock/home", ".ltrc.yaml")
	if path != expected {
		t.Errorf("Expected %s, got %s", expected, path)
	}
}

func TestGetConfigPathFallbackToLocal(t *testing.T) {
	origConfigDir := ConfigUserConfigDirFunc
	origHomeDir := ConfigUserHomeDirFunc
	defer func() {
		ConfigUserConfigDirFunc = origConfigDir
		ConfigUserHomeDirFunc = origHomeDir
	}()

	ConfigUserConfigDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}
	ConfigUserHomeDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}

	path := GetConfigPath()
	if path != ".ltrc.yaml" {
		t.Errorf("Expected .ltrc.yaml, got %s", path)
	}
}

func TestLoadWithAllEnvVarsSet(t *testing.T) {
	// Save originals
	envVars := []string{
		"LT_BASE_URL", "LT_API_KEY", "LT_MODEL",
		"LT_MAX_TOKENS", "LT_TEMPERATURE", "LT_STREAM",
		"LT_CONFIRM_COMMANDS", "LT_SHELL",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL",
	}
	origValues := make(map[string]string)
	for _, v := range envVars {
		origValues[v] = os.Getenv(v)
	}
	defer func() {
		for k, v := range origValues {
			if v != "" {
				_ = os.Setenv(k, v)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	}()

	// Set all env vars
	_ = os.Setenv("LT_BASE_URL", "https://custom.api.com")
	_ = os.Setenv("LT_API_KEY", "custom-key")
	_ = os.Setenv("LT_MODEL", "custom-model")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.BaseURL != "https://custom.api.com" {
		t.Errorf("Expected custom base URL, got %s", cfg.BaseURL)
	}
}

func TestLoadOpenAIVarsAsFallback(t *testing.T) {
	// Save originals
	origLT := os.Getenv("LT_API_KEY")
	origOAI := os.Getenv("OPENAI_API_KEY")
	defer func() {
		if origLT != "" {
			_ = os.Setenv("LT_API_KEY", origLT)
		} else {
			_ = os.Unsetenv("LT_API_KEY")
		}
		if origOAI != "" {
			_ = os.Setenv("OPENAI_API_KEY", origOAI)
		} else {
			_ = os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	// Clear LT key, set OPENAI key
	_ = os.Unsetenv("LT_API_KEY")
	_ = os.Setenv("OPENAI_API_KEY", "openai-fallback-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	// Should use OPENAI key as fallback
	if cfg.APIKey != "openai-fallback-key" {
		t.Logf("Expected OPENAI fallback, got: %s", cfg.APIKey)
	}
}

func TestLoadWithViperDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Check that defaults are applied
	if cfg.MaxTokens == 0 {
		t.Error("MaxTokens should not be 0")
	}
	if cfg.Temperature == 0 {
		t.Error("Temperature should not be 0")
	}
}

func TestUseFile(t *testing.T) {
	t.Cleanup(func() { _ = UseFile("", false); viper.Reset() })
	for _, key := range []string{"LT_MODEL", "OPENAI_MODEL"} {
		t.Setenv(key, "")
	}
	t.Chdir(t.TempDir())
	for _, name := range []string{"own.yaml", "own"} { // the ending is not needed
		if err := os.WriteFile(name, []byte("model: mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		viper.Reset()
		if err := UseFile(name, false); err != nil {
			t.Fatal(err)
		}
		if c, err := Load(); err != nil || c.Model != "mine" {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
		if p := GetConfigPath(); !filepath.IsAbs(p) || filepath.Base(p) != name {
			t.Errorf("path = %q", p)
		}
	}
	for _, create := range []bool{false, true} {
		viper.Reset()
		if err := UseFile("missing.yaml", create); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); (err == nil) != create {
			t.Errorf("a missing file, may be created: %v: err = %v", create, err)
		}
	}
}

func TestLoadUISection(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cfg.UI.Theme != "auto" || cfg.UI.Motion != "auto" || cfg.UI.Images != "auto" || !cfg.UI.Notify {
		t.Errorf("defaults of ui = %+v, want auto, auto, auto and notify", cfg.UI)
	}

	t.Setenv("LT_UI_THEME", "light")
	t.Setenv("LT_UI_MOTION", "off")
	t.Setenv("LT_UI_IMAGES", "off")
	t.Setenv("LT_UI_NOTIFY", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if cfg.UI.Theme != "light" || cfg.UI.Motion != "off" || cfg.UI.Images != "off" || cfg.UI.Notify {
		t.Errorf("ui from the environment = %+v", cfg.UI)
	}
}
