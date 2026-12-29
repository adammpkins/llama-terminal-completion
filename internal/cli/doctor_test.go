package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// executeDoctor runs `lt doctor [flags]` through rootCmd and returns stdout,
// stderr and the command's error. It resets viper first so the config search
// starts clean, and restores the global flag variables afterwards.
func executeDoctor(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	viper.Reset()
	var out, errs bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errs)
	rootCmd.SetArgs(append([]string{"doctor"}, args...))
	err := rootCmd.Execute()
	rootCmd.SetOut(nil)
	rootCmd.SetErr(nil)
	rootCmd.SetArgs(nil)
	t.Cleanup(func() {
		doctorJSON = false
		baseURL = ""
		apiKey = ""
		model = ""
	})
	return out.String(), errs.String(), err
}

// fakeGit puts a dummy git executable on PATH and returns the folder it
// lives in, so the git check has a deterministic answer.
func fakeGit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"git", "git.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func TestDoctorCmdHappyPath(t *testing.T) {
	bodies, configDir := agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL
	gitDir := fakeGit(t)

	out, _, err := executeDoctor(t, "--base-url", base, "--model", "test-model")
	if err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, out)
	}

	cfgPath := filepath.Join(configDir, "config.yaml")
	wantChat := regexp.MustCompile(`^ok  chat  answered in \d+(\.\d+)?(µs|ms|s)$`)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d lines:\n%s", len(lines), out)
	}
	want := []string{
		"checking " + base + " (model test-model)",
		"ok  config  no config file at " + cfgPath + "; using defaults",
		"ok  state folder  create, write and delete succeeded in " + configDir,
		"ok  endpoint  server reachable at " + base + "/models",
		"ok  model  model test-model is available",
	}
	for i, w := range want {
		if lines[i] != w {
			t.Errorf("line %d = %q, want %q", i, lines[i], w)
		}
	}
	if !wantChat.MatchString(lines[5]) {
		t.Errorf("chat line = %q", lines[5])
	}
	if lines[6] != "ok  tool calls  model called get_current_time" {
		t.Errorf("tool line = %q", lines[6])
	}
	if lines[7] != "ok  context  context window is 32768 tokens" {
		t.Errorf("context line = %q", lines[7])
	}
	gitA := "ok  git  git found at " + filepath.Join(gitDir, "git")
	gitB := "ok  git  git found at " + filepath.Join(gitDir, "git.exe")
	if lines[8] != gitA && lines[8] != gitB {
		t.Errorf("git line = %q", lines[8])
	}
	if lines[9] != `Ready. Try: lt agent "what does this project do?"` {
		t.Errorf("last line = %q", lines[9])
	}
	if len(*bodies) != 2 || !strings.Contains((*bodies)[0], "Reply with OK.") || !strings.Contains((*bodies)[0], "test-model") {
		t.Errorf("chat requests = %d, first = %s", len(*bodies), (*bodies)[0])
	}
}

func TestDoctorCmdBrokenConfigIsTheOnlyFailure(t *testing.T) {
	_, configDir := agentSandbox(t)
	base := cfg.BaseURL
	cfgPath := filepath.Join(configDir, "config.yaml")
	put(t, cfgPath, "base_url: [broken\n")

	out, errs, err := executeDoctor(t, "--base-url", base, "--model", "test-model")
	if err == nil || err.Error() != "1 of 8 checks failed" {
		t.Fatalf("err = %v, want '1 of 8 checks failed'\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if lines[0] != "checking "+base+" (model test-model)" {
		t.Errorf("first line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "fail  config  invalid YAML in "+cfgPath+": ") {
		t.Errorf("config line = %q", lines[1])
	}
	if !strings.Contains(out, "skip  endpoint  skipped: config check failed") || !strings.Contains(out, "ok  state folder") {
		t.Errorf("a broken config must skip only the server checks:\n%s", out)
	}
	if strings.Contains(out, "Ready.") {
		t.Error("a failing run must not end ready")
	}
	if !strings.Contains(errs, "Error: 1 of 8 checks failed") {
		t.Errorf("stderr = %q", errs)
	}
	if strings.Contains(errs, "Usage:") || strings.Contains(errs, "Available Commands") {
		t.Errorf("help was repeated on error:\n%s", errs)
	}
}

func TestDoctorCmdJSON(t *testing.T) {
	_, configDir := agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL
	gitDir := fakeGit(t)

	out, _, err := executeDoctor(t, "--json", "--base-url", base, "--model", "test-model")
	if err != nil {
		t.Fatalf("doctor --json failed: %v\n%s", err, out)
	}
	if !strings.HasPrefix(out, "[\n") || !strings.HasSuffix(out, "\n]\n") {
		t.Fatalf("output is not one JSON array:\n%s", out)
	}
	var got []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Detail string `json:"detail"`
		Fix    string `json:"fix"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	wantNames := []string{"config", "state folder", "endpoint", "model", "chat", "tool calls", "context", "git"}
	if len(got) != len(wantNames) {
		t.Fatalf("got %d entries, want %d:\n%s", len(got), len(wantNames), out)
	}
	for i, n := range wantNames {
		if got[i].Name != n || got[i].Status != "ok" {
			t.Errorf("entry %d = %+v, want name %q status ok", i, got[i], n)
		}
	}
	if got[0].Detail != "no config file at "+filepath.Join(configDir, "config.yaml")+"; using defaults" {
		t.Errorf("config detail = %q", got[0].Detail)
	}
	gitA := "git found at " + filepath.Join(gitDir, "git")
	gitB := "git found at " + filepath.Join(gitDir, "git.exe")
	if got[7].Detail != gitA && got[7].Detail != gitB {
		t.Errorf("git detail = %q", got[7].Detail)
	}
	if strings.Contains(out, "checking ") || strings.Contains(out, "Ready.") {
		t.Errorf("human output leaked into --json:\n%s", out)
	}
}

func TestDoctorCmdFailsWhenEndpointIsDown(t *testing.T) {
	_, configDir := agentSandbox(t)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	out, _, err := executeDoctor(t, "--base-url", url, "--model", "test-model")
	if err == nil || err.Error() != "1 of 8 checks failed" {
		t.Fatalf("err = %v, want '1 of 8 checks failed'\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d lines:\n%s", len(lines), out)
	}
	if lines[0] != "checking "+url+" (model test-model)" {
		t.Errorf("first line = %q", lines[0])
	}
	if lines[1] != "ok  config  no config file at "+filepath.Join(configDir, "config.yaml")+"; using defaults" {
		t.Errorf("config line = %q", lines[1])
	}
	if !strings.HasPrefix(lines[3], "fail  endpoint  cannot connect to "+url+"/models: ") {
		t.Errorf("endpoint line = %q", lines[3])
	}
	if lines[4] != strings.Repeat(" ", 16)+"fix: start the server (ollama serve) or set base_url" {
		t.Errorf("fix line = %q", lines[4])
	}
	for i, name := range []string{"model", "chat", "tool calls", "context"} {
		if lines[5+i] != "skip  "+name+"  skipped: endpoint check failed" {
			t.Errorf("line %d = %q", 5+i, lines[5+i])
		}
	}
	gitLine := lines[9]
	if !strings.HasPrefix(gitLine, "ok  git  git found at ") &&
		gitLine != "warn  git  git not found on PATH (undo and the repository map need it)" {
		t.Errorf("git line = %q", gitLine)
	}
	if strings.Contains(out, "Ready.") {
		t.Error("a failing run must not end ready")
	}
}

func TestDoctorCmdReportsAMissingModel(t *testing.T) {
	agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL

	out, _, err := executeDoctor(t, "--base-url", base, "--model", "no-such-model")
	if err == nil || err.Error() != "1 of 8 checks failed" {
		t.Fatalf("err = %v, want '1 of 8 checks failed'\n%s", err, out)
	}
	if !strings.Contains(out, "fail  model  model no-such-model is not in the server's list (available: test-model)") {
		t.Errorf("missing model line:\n%s", out)
	}
	if !strings.Contains(out, "answered in ") || !strings.Contains(out, "ok  tool calls  model called get_current_time") {
		t.Errorf("the checks after the model did not run:\n%s", out)
	}
	if !strings.Contains(out, "warn  context  context window unknown (the server did not report one)") {
		t.Errorf("context line:\n%s", out)
	}
}

func TestDoctorCmdHidesTheKey(t *testing.T) {
	agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL

	out, errs, err := executeDoctor(t, "--base-url", base, "--model", "test-model", "--api-key", "secret-doctor-key-123")
	if err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, out)
	}
	if strings.Contains(out, "secret-doctor-key-123") || strings.Contains(errs, "secret-doctor-key-123") {
		t.Error("the API key leaked into the output")
	}
}

func TestDoctorCmdWarnsWhenGitIsMissing(t *testing.T) {
	agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL
	t.Setenv("PATH", t.TempDir())

	out, _, err := executeDoctor(t, "--base-url", base, "--model", "test-model")
	if err != nil {
		t.Fatalf("a warning must not fail the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "warn  git  git not found on PATH (undo and the repository map need it)") {
		t.Errorf("git warning missing:\n%s", out)
	}
	if !strings.Contains(out, `Ready. Try: lt agent "what does this project do?"`) {
		t.Error("a run without failures must end ready")
	}
}

func TestDoctorCmdUsesTheConfigFileViperFound(t *testing.T) {
	_, configDir := agentSandbox(t, answer("OK"), toolCall("get_current_time", "{}"))
	base := cfg.BaseURL
	cfgPath := filepath.Join(configDir, "config.yaml")
	put(t, cfgPath, "base_url: "+base+"\nmodel: test-model\n")

	out, _, err := executeDoctor(t)
	if err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "ok  config  config file is valid at "+cfgPath) {
		t.Errorf("config line:\n%s", out)
	}
	if !strings.Contains(out, "checking "+base+" (model test-model)") {
		t.Errorf("the values from the config file were not used:\n%s", out)
	}
}
