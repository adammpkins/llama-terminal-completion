package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
	"github.com/spf13/viper"
)

// Config holds all configuration for LlamaTerm
type Config struct {
	// API Configuration
	BaseURL     string  `mapstructure:"base_url"`
	APIKey      string  `mapstructure:"api_key"`
	APIKeyEnv   string  `mapstructure:"api_key_env"` // the variable that holds the key
	Model       string  `mapstructure:"model"`
	MaxTokens   int     `mapstructure:"max_tokens"`
	Temperature float64 `mapstructure:"temperature"`

	// Behavior
	Stream          bool   `mapstructure:"stream"`
	ConfirmCommands bool   `mapstructure:"confirm_commands"`
	Shell           string `mapstructure:"shell"`
	DefaultRole     string `mapstructure:"default_role"`

	// Structured output: "auto" (try native, fall back to prompt), "native", or "prompt".
	StructuredOutputMode string `mapstructure:"structured_output_mode"`

	// RAG / embeddings
	EmbeddingModel string `mapstructure:"embedding_model"`

	// Agent. ContextWindow is the number of tokens the server accepts; 0 asks
	// the server. AgentMaxTokens limits one agent answer; 0 picks a size that
	// fits the window, because MaxTokens does not know it.
	ContextWindow  int  `mapstructure:"context_window"`
	AgentMaxTokens int  `mapstructure:"agent_max_tokens"`
	RepoMap        bool `mapstructure:"repo_map"`
	Subagents      bool `mapstructure:"subagents"`
	Memory         bool `mapstructure:"memory"` // notes about a project that outlive a session

	// Orchestration. Models are extra models subagents and swarms may use;
	// GPUs tell the scheduler how much memory each card has.
	Models []ModelEntry `mapstructure:"models"`

	// Conjure. ConjureRegistry is where lt conjure looks for shared recipes;
	// "off" never contacts it.
	ConjureRegistry string `mapstructure:"conjure_registry"`

	// UI is the look of the full-screen chats.
	UI   UIConfig   `mapstructure:"ui"`
	GPUs []GPUEntry `mapstructure:"gpus"`
}

// ModelEntry declares one model the user can pin work to by Name.
type ModelEntry struct {
	Name  string `mapstructure:"name"`  // the short handle, e.g. "fast"
	Model string `mapstructure:"model"` // the server's model ID
	// BaseURL defaults to the main base_url. The main API key is only ever
	// sent to the main base_url; another server needs APIKeyEnv.
	BaseURL       string  `mapstructure:"base_url"`
	APIKeyEnv     string  `mapstructure:"api_key_env"`
	GPU           string  `mapstructure:"gpu"`          // a GPUEntry ID; "" is the first card
	VRAMGB        float64 `mapstructure:"vram_gb"`      // 0 = unknown: it gets the card to itself
	MaxParallel   int     `mapstructure:"max_parallel"` // requests at once; 0 = 1
	ContextWindow int     `mapstructure:"context_window"`
	GoodFor       string  `mapstructure:"good_for"` // a hint shown to the orchestrating model
}

// UIConfig is the look of the full-screen chats. An empty value means "auto".
type UIConfig struct {
	Theme  string `mapstructure:"theme"`  // auto, dark or light
	Motion string `mapstructure:"motion"` // auto (follows the system's reduced-motion setting), on or off
	Images string `mapstructure:"images"` // auto (pictures where the terminal can draw them) or off
	Notify bool   `mapstructure:"notify"` // a desktop notification when the window is not focused
}

// GPUEntry declares one graphics card.
type GPUEntry struct {
	ID     string  `mapstructure:"id"`
	VRAMGB float64 `mapstructure:"vram_gb"`
}

// DefaultMaxTokens leaves room for a long answer, and for a model that thinks
// first: its thoughts count too.
const DefaultMaxTokens = 8192

// DefaultConfig returns the default configuration
func DefaultConfig() *Config {
	return &Config{
		BaseURL:              "http://localhost:11434/v1",
		APIKey:               "",
		Model:                "llama3.2",
		MaxTokens:            DefaultMaxTokens,
		Temperature:          0.7,
		Stream:               true,
		ConfirmCommands:      true,
		Shell:                "", // found by shellrun.ResolveShell
		StructuredOutputMode: "auto",
		EmbeddingModel:       "nomic-embed-text",
		RepoMap:              true,
		Subagents:            true,
		Memory:               true,
		ConjureRegistry:      conjure.DefaultRegistry,
		UI:                   UIConfig{Theme: "auto", Motion: "auto", Images: "auto", Notify: true},
	}
}

// namedFile is the file given with --config, an absolute path, or "".
var (
	namedFile string
	mayBeNew  bool
)

// UseFile makes path the only config file; "" goes back to the usual places.
// Loading fails when there is no such file, unless the command may create it.
func UseFile(path string, create bool) error {
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		path = abs
	}
	namedFile, mayBeNew = path, create
	return nil
}

// Load reads configuration from file and environment variables
func Load() (*Config, error) {
	cfg := DefaultConfig()

	// Set up config file paths
	viper.SetConfigName("config")
	viper.SetConfigType("yaml")

	// Add config paths in order of priority (first match wins)
	// 1. User config dir (~/Library/Application Support/lt on macOS, ~/.config/lt on Linux)
	if configDir, err := os.UserConfigDir(); err == nil {
		viper.AddConfigPath(filepath.Join(configDir, "lt"))
	}
	// 2. Home directory ~/.config/lt (explicit for Linux compatibility)
	if home, err := os.UserHomeDir(); err == nil {
		viper.AddConfigPath(filepath.Join(home, ".config", "lt"))
	}
	// Not the current directory: a project could point lt, and the API key from
	// the environment, at a server of its own.

	viper.SetConfigFile(namedFile) // "" changes nothing

	// Environment variable bindings
	viper.SetEnvPrefix("LT")
	viper.AutomaticEnv()

	// Also support OPENAI_* environment variables
	_ = viper.BindEnv("api_key", "LT_API_KEY", "OPENAI_API_KEY")
	_ = viper.BindEnv("api_key_env", "LT_API_KEY_ENV")
	_ = viper.BindEnv("base_url", "LT_BASE_URL", "OPENAI_BASE_URL")
	_ = viper.BindEnv("model", "LT_MODEL", "OPENAI_MODEL")

	// AutomaticEnv does not reliably bind keys that are only read via Unmarshal,
	// so bind the remaining settings explicitly for LT_* overrides.
	_ = viper.BindEnv("max_tokens", "LT_MAX_TOKENS")
	_ = viper.BindEnv("temperature", "LT_TEMPERATURE")
	_ = viper.BindEnv("stream", "LT_STREAM")
	_ = viper.BindEnv("confirm_commands", "LT_CONFIRM_COMMANDS")
	_ = viper.BindEnv("shell", "LT_SHELL")
	_ = viper.BindEnv("default_role", "LT_DEFAULT_ROLE")
	_ = viper.BindEnv("structured_output_mode", "LT_STRUCTURED_OUTPUT_MODE")
	_ = viper.BindEnv("embedding_model", "LT_EMBEDDING_MODEL")
	_ = viper.BindEnv("context_window", "LT_CONTEXT_WINDOW")
	_ = viper.BindEnv("agent_max_tokens", "LT_AGENT_MAX_TOKENS")
	_ = viper.BindEnv("repo_map", "LT_REPO_MAP")
	_ = viper.BindEnv("subagents", "LT_SUBAGENTS")
	_ = viper.BindEnv("memory", "LT_MEMORY")
	_ = viper.BindEnv("conjure_registry", "LT_CONJURE_REGISTRY")
	_ = viper.BindEnv("ui.theme", "LT_UI_THEME")
	_ = viper.BindEnv("ui.motion", "LT_UI_MOTION")
	_ = viper.BindEnv("ui.images", "LT_UI_IMAGES")
	_ = viper.BindEnv("ui.notify", "LT_UI_NOTIFY")

	// Read config file (ignore if not found)
	if err := viper.ReadInConfig(); err != nil {
		_, none := err.(viper.ConfigFileNotFoundError)
		none = none || mayBeNew && errors.Is(err, fs.ErrNotExist)
		if !none {
			return nil, fmt.Errorf("error reading config: %w", err)
		}
	}

	// Unmarshal into config struct
	if err := viper.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("error parsing config: %w", err)
	}

	// A named key variable beats the file's api_key, and it also clears a key
	// that came from OPENAI_API_KEY: that one must never go to a server whose
	// key was named otherwise. LT_API_KEY still wins over both.
	if cfg.APIKeyEnv != "" && os.Getenv("LT_API_KEY") == "" {
		cfg.APIKey = os.Getenv(cfg.APIKeyEnv)
	}

	return cfg, nil
}

// Injectable functions for testing
var (
	ConfigUserConfigDirFunc = os.UserConfigDir
	ConfigUserHomeDirFunc   = os.UserHomeDir
)

// GetConfigPath returns the path where config file should be stored
func GetConfigPath() string {
	if namedFile != "" {
		return namedFile
	}
	if configDir, err := ConfigUserConfigDirFunc(); err == nil {
		return filepath.Join(configDir, "lt", "config.yaml")
	}
	if home, err := ConfigUserHomeDirFunc(); err == nil {
		return filepath.Join(home, ".ltrc.yaml")
	}
	return ".ltrc.yaml"
}
