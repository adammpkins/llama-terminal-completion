package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

func TestPackMakeAndInstall(t *testing.T) {
	resetSetup(t)
	agentSandbox(t)
	models, target, dir := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "pack")
	exe := filepath.Join(t.TempDir(), "lt.exe")
	put(t, exe, "PROGRAM")
	put(t, "OllamaSetup.exe", "INSTALLER")
	// sha256 of "W"
	const sum = "fcb5f40df9be6bae66c1d77a6c15968866a9e6cbd7314ca432b019d17392f6f4"
	put(t, filepath.Join(models, "blobs", "sha256-"+sum), "W")
	put(t, filepath.Join(models, "manifests", "registry.ollama.ai", "library", "tiny", "latest"), `{"layers":[{"digest":"sha256:`+sum+`"}]}`)
	packProgram = func() (string, error) { return exe, nil }
	t.Cleanup(func() {
		packProgram = os.Executable
		packFlags.model, packFlags.add, packFlags.modelsDir, packFlags.yes = "", nil, "", false
	})

	packFlags.model, packFlags.modelsDir, packFlags.add = "tiny", models, []string{"OllamaSetup.exe"}
	if out, err := bg(packMake, dir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fileIs(t, filepath.Join(dir, "lt.exe"), "PROGRAM")
	fileIs(t, filepath.Join(dir, "OllamaSetup.exe"), "INSTALLER")

	srv := httptest.NewServer(http.NotFoundHandler())
	setupOllamaPort = portOf(t, srv.URL)
	srv.Close() // Ollama is not installed yet
	packFlags.modelsDir, packFlags.yes = target, true
	out, err := bg(packInstall, dir)
	if err != nil || !strings.Contains(out, "Ollama is not running") {
		t.Fatalf("%v\n%s", err, out)
	}
	fileIs(t, filepath.Join(target, "blobs", "sha256-"+sum), "W")
	_, name, _, err := readConfigValues(config.GetConfigPath())
	if err != nil || name != "tiny" {
		t.Errorf("configured model = %q, %v", name, err)
	}

	up := ollamaSrv(t)
	setupOllamaPort = portOf(t, up.URL)
	asked := ""
	setupCheckModel = func(_ context.Context, _, _, model string) error { asked = model; return nil }
	if out, err := bg(packInstall, dir); err != nil || asked != "tiny" || !strings.Contains(out, "Ready.") {
		t.Errorf("asked %q, %v\n%s", asked, err, out)
	}
	if _, err := bg(packInstall, target); err == nil || !strings.Contains(err.Error(), "not a pack") {
		t.Errorf("a folder without a pack: %v", err)
	}
}
