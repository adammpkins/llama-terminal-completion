package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCheckFile(t *testing.T) {
	for _, e := range envNames {
		for _, name := range e.vars {
			t.Setenv(name, "")
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	text := "model: a\nbase_url: http://x/v1\nmax_token: 5\nui:\n  theme: dark\n  colour: red\nmodels:\n  - name: fast\n    modell: b\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_MODEL", "b")
	t.Setenv("LT_BASE_URL", "http://x/v1") // the same as in the file
	t.Setenv("OPENAI_API_KEY", "k")        // the file sets none
	unknown, replacedBy, err := CheckFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"max_token", "models[0].modell", "ui.colour"}; !slices.Equal(unknown, want) {
		t.Errorf("unknown = %q, want %q", unknown, want)
	}
	if want := []string{"OPENAI_MODEL"}; !slices.Equal(replacedBy, want) {
		t.Errorf("replacedBy = %q, want %q", replacedBy, want)
	}
}
