package config

import (
	"os"
	"strings"
	"testing"
)

// TestMain keeps the developer's own settings out of the tests: they would
// change results, and a failing test would print the API key.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "lt-config-test")
	if err != nil {
		panic(err)
	}
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		if err := os.Setenv(key, dir); err != nil {
			panic(err)
		}
	}
	for _, v := range os.Environ() {
		if key, _, _ := strings.Cut(v, "="); strings.HasPrefix(key, "LT_") || strings.HasPrefix(key, "OPENAI_") {
			if err := os.Unsetenv(key); err != nil {
				panic(err)
			}
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
