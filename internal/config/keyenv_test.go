package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

func TestAPIKeyEnv(t *testing.T) {
	t.Cleanup(func() { _ = UseFile("", false); viper.Reset() })
	for _, tt := range []struct {
		name, file string
		env        map[string]string
		want       string
	}{
		{"named variable", "api_key_env: MY_KEY\n", map[string]string{"MY_KEY": "mine"}, "mine"},
		{"LT_API_KEY wins", "api_key_env: MY_KEY\n", map[string]string{"MY_KEY": "mine", "LT_API_KEY": "lt"}, "lt"},
		{"it wins over the file", "api_key: file\napi_key_env: MY_KEY\n", map[string]string{"MY_KEY": "mine"}, "mine"},
		{"never the key of another service", "api_key_env: MY_KEY\n", map[string]string{"OPENAI_API_KEY": "openai"}, ""},
		{"nor while it is set", "api_key_env: MY_KEY\n", map[string]string{"OPENAI_API_KEY": "openai", "MY_KEY": "mine"}, "mine"},
		{"not set: as before", "api_key: file\n", map[string]string{"MY_KEY": "mine"}, "file"},
		{"from a variable", "model: m\n", map[string]string{"LT_API_KEY_ENV": "MY_KEY", "MY_KEY": "mine"}, "mine"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			for _, k := range []string{"LT_API_KEY", "OPENAI_API_KEY", "MY_KEY", "LT_API_KEY_ENV"} {
				t.Setenv(k, tt.env[k])
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := UseFile(path, false); err != nil {
				t.Fatal(err)
			}
			c, err := Load()
			if err != nil || c.APIKey != tt.want {
				t.Errorf("key %q, want %q (%v)", c.APIKey, tt.want, err)
			}
		})
	}
}
