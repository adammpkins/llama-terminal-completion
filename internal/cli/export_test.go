package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// exportOpts is one `lt export lora` invocation for a test.
type exportOpts struct {
	output   string
	force    bool
	keep     bool
	dry      bool
	sessions []string
}

// runExportCmd runs `lt export lora` with the given flags and returns stdout,
// stderr and the error. The package-level flag variables are reset after it.
func runExportCmd(t *testing.T, opts exportOpts) (string, string, error) {
	t.Helper()
	oldOutput, oldForce, oldKeep, oldDry, oldSel := exportOutput, exportForce, exportKeepTools, exportDryRun, exportSessionSel
	if opts.output == "" {
		opts.output = "lt-dataset.jsonl"
	}
	exportOutput, exportForce, exportKeepTools, exportDryRun, exportSessionSel = opts.output, opts.force, opts.keep, opts.dry, opts.sessions
	t.Cleanup(func() {
		exportOutput, exportForce, exportKeepTools, exportDryRun, exportSessionSel = oldOutput, oldForce, oldKeep, oldDry, oldSel
	})
	var out, log bytes.Buffer
	exportLoraCmd.SetOut(&out)
	exportLoraCmd.SetErr(&log)
	t.Cleanup(func() {
		exportLoraCmd.SetOut(nil)
		exportLoraCmd.SetErr(nil)
	})
	err := exportLoraCmd.RunE(exportLoraCmd, nil)
	return out.String(), log.String(), err
}

// wireMsg is one message of an exported example, as written to the file.
type wireMsg struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	ToolCalls  []struct {
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type wireExample struct {
	Messages []wireMsg `json:"messages"`
}

func decodeExamples(t *testing.T, s string) []wireExample {
	t.Helper()
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	out := make([]wireExample, 0, len(lines))
	for _, l := range lines {
		var e wireExample
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("not a JSON line: %q (%v)", l, err)
		}
		out = append(out, e)
	}
	return out
}

func seedSession(t *testing.T, name string, msgs ...client.ChatMessage) {
	t.Helper()
	if err := saveSession(name, "test-model", msgs); err != nil {
		t.Fatal(err)
	}
}

func seedChat(t *testing.T, id string, msgs ...client.ChatMessage) {
	t.Helper()
	if err := saveConversation(&Conversation{ID: id, Model: "test-model", Messages: msgs}); err != nil {
		t.Fatal(err)
	}
}

func TestExportCmdWritesSessionsAndChats(t *testing.T) {
	agentSandbox(t)
	seedSession(t, "alpha",
		client.ChatMessage{Role: "system", Content: "You are a helpful assistant."},
		client.ChatMessage{Role: "user", Content: "What is the capital of France?"},
		client.ChatMessage{Role: "assistant", Content: "The capital of France is Paris, which has been the country's seat of government since 1528."},
		client.ChatMessage{Role: "user", Content: "And the currency?"},
		client.ChatMessage{Role: "assistant", Content: "Euro."},
	)
	seedChat(t, "2026-01-01_000000",
		client.ChatMessage{Role: "user", Content: "Say hello in German."},
		client.ChatMessage{Role: "assistant", Content: "Hallo! Here is a friendly greeting in German for you."},
	)

	out, log, err := runExportCmd(t, exportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	wantLog := `conversations scanned: 2
examples written: 2
turns skipped, answer too short or tool result missing: 1
turns skipped, tool call declined or blocked: 0
examples skipped, too large: 0
duplicate examples dropped: 0
secrets redacted: 0
Read the file before training: redaction finds common secrets, not every one.
`
	if log != wantLog {
		t.Errorf("stderr = %q, want %q", log, wantLog)
	}

	fi, err := os.Stat("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ex := decodeExamples(t, string(data))
	if len(ex) != 2 {
		t.Fatalf("%d examples, want 2", len(ex))
	}
	if got := ex[0].Messages; len(got) != 3 ||
		got[0].Role != "system" || got[0].Content != "You are a helpful assistant." ||
		got[1].Role != "user" || got[1].Content != "What is the capital of France?" ||
		got[2].Role != "assistant" || got[2].Content != "The capital of France is Paris, which has been the country's seat of government since 1528." {
		t.Errorf("session example = %+v", got)
	}
	if got := ex[1].Messages; len(got) != 2 ||
		got[0].Role != "user" || got[0].Content != "Say hello in German." ||
		got[1].Role != "assistant" || got[1].Content != "Hallo! Here is a friendly greeting in German for you." {
		t.Errorf("chat example = %+v", got)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".lt-export-") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestExportCmdRefusesToOverwrite(t *testing.T) {
	agentSandbox(t)
	seedSession(t, "alpha",
		client.ChatMessage{Role: "user", Content: "What is the capital of France?"},
		client.ChatMessage{Role: "assistant", Content: "The capital of France is Paris, which has been the country's seat of government since 1528."},
	)
	if _, _, err := runExportCmd(t, exportOpts{}); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	seedSession(t, "beta",
		client.ChatMessage{Role: "user", Content: "What is the capital of Spain?"},
		client.ChatMessage{Role: "assistant", Content: "The capital of Spain is Madrid, where the royal palace stands."},
	)
	_, _, err = runExportCmd(t, exportOpts{})
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v, want refusal naming --force", err)
	}
	same, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if string(same) != string(first) {
		t.Error("the existing file changed without --force")
	}

	if _, _, err := runExportCmd(t, exportOpts{force: true}); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if string(second) == string(first) {
		t.Error("--force did not replace the file")
	}
	ex := decodeExamples(t, string(second))
	if len(ex) != 2 {
		t.Fatalf("%d examples after --force, want 2", len(ex))
	}
	if ex[1].Messages[0].Content != "What is the capital of Spain?" {
		t.Errorf("second example = %+v", ex[1])
	}
}

func TestExportCmdStdout(t *testing.T) {
	agentSandbox(t)
	seedSession(t, "alpha",
		client.ChatMessage{Role: "user", Content: "What is the capital of France?"},
		client.ChatMessage{Role: "assistant", Content: "The capital of France is Paris, which has been the country's seat of government since 1528."},
	)

	out, log, err := runExportCmd(t, exportOpts{output: "-"})
	if err != nil {
		t.Fatal(err)
	}
	ex := decodeExamples(t, out)
	if len(ex) != 1 {
		t.Fatalf("stdout has %d examples, want 1: %q", len(ex), out)
	}
	if ex[0].Messages[0].Role != "user" || ex[0].Messages[0].Content != "What is the capital of France?" {
		t.Errorf("example = %+v", ex[0])
	}
	if !strings.Contains(log, "examples written: 1") {
		t.Errorf("stderr = %q, want the summary", log)
	}
	if _, err := os.Stat("lt-dataset.jsonl"); !os.IsNotExist(err) {
		t.Error("a file was written despite -o -")
	}
}

func TestExportCmdSessionFilter(t *testing.T) {
	agentSandbox(t)
	seedSession(t, "aaa",
		client.ChatMessage{Role: "user", Content: "First question here?"},
		client.ChatMessage{Role: "assistant", Content: "A long enough answer about the first question."},
	)
	seedSession(t, "bbb",
		client.ChatMessage{Role: "user", Content: "Second question here?"},
		client.ChatMessage{Role: "assistant", Content: "A long enough answer about the second question."},
	)
	seedChat(t, "2026-01-01_000000",
		client.ChatMessage{Role: "user", Content: "Chat question here?"},
		client.ChatMessage{Role: "assistant", Content: "A long enough answer about the chat question."},
	)

	_, log, err := runExportCmd(t, exportOpts{sessions: []string{"aaa"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "conversations scanned: 1") {
		t.Errorf("stderr = %q, want only the selected session", log)
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	ex := decodeExamples(t, text)
	if len(ex) != 1 || ex[0].Messages[0].Content != "First question here?" {
		t.Fatalf("examples = %+v", ex)
	}
	if strings.Contains(text, "Second question") || strings.Contains(text, "Chat question") {
		t.Error("the filter let other sources into the file")
	}
}

func TestExportCmdUnknownSession(t *testing.T) {
	agentSandbox(t)
	_, _, err := runExportCmd(t, exportOpts{sessions: []string{"nope"}})
	if err == nil || !strings.Contains(err.Error(), `unknown session "nope"`) {
		t.Fatalf("err = %v, want unknown session", err)
	}
	if _, err := os.Stat("lt-dataset.jsonl"); !os.IsNotExist(err) {
		t.Error("a file was written for an unknown session")
	}
}

func TestExportCmdSkipsUnreadableSession(t *testing.T) {
	agentSandbox(t)
	put(t, filepath.Join(getSessionsDir(), "zz-broken.json"), "{not json")
	seedSession(t, "good",
		client.ChatMessage{Role: "user", Content: "What does errno 13 mean?"},
		client.ChatMessage{Role: "assistant", Content: "It means permission denied: the process may not touch that path."},
	)

	_, log, err := runExportCmd(t, exportOpts{})
	if err != nil {
		t.Fatalf("an unreadable session must not stop the export: %v", err)
	}
	if !strings.Contains(log, "zz-broken.json") {
		t.Errorf("stderr = %q, want the broken file named", log)
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ex := decodeExamples(t, string(data))
	if len(ex) != 1 || ex[0].Messages[0].Content != "What does errno 13 mean?" {
		t.Fatalf("examples = %+v", ex)
	}
}

func TestExportCmdDryRun(t *testing.T) {
	agentSandbox(t)
	seedSession(t, "alpha",
		client.ChatMessage{Role: "user", Content: "What is the capital of France?"},
		client.ChatMessage{Role: "assistant", Content: "The capital of France is Paris, which has been the country's seat of government since 1528."},
	)

	out, log, err := runExportCmd(t, exportOpts{dry: true})
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	if _, err := os.Stat("lt-dataset.jsonl"); !os.IsNotExist(err) {
		t.Error("dry-run wrote a file")
	}
	if !strings.Contains(log, "examples to write: 1") || strings.Contains(log, "examples written") {
		t.Errorf("stderr = %q, want a dry-run count", log)
	}
}

func TestExportCmdKeepTools(t *testing.T) {
	agentSandbox(t)
	msgs := []client.ChatMessage{
		{Role: "user", Content: "List the files in the current folder."},
		{Role: "assistant", Content: "", ToolCalls: []client.ToolCall{{ID: "c1", Type: "function", Function: client.FunctionCall{Name: "list_dir", Arguments: `{"path":"."}`}}}},
		{Role: "tool", ToolCallID: "c1", Name: "list_dir", Content: "a.txt\nb.txt"},
		{Role: "assistant", Content: "There are two files: a.txt and b.txt, as listed above."},
	}
	seedChat(t, "2026-01-01_000000", msgs...)

	if _, _, err := runExportCmd(t, exportOpts{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ex := decodeExamples(t, string(data))
	if len(ex) != 1 || len(ex[0].Messages) != 2 {
		t.Fatalf("without --keep-tools: %+v", ex)
	}
	if ex[0].Messages[0].Role != "user" || ex[0].Messages[1].Role != "assistant" {
		t.Errorf("roles = [%s %s]", ex[0].Messages[0].Role, ex[0].Messages[1].Role)
	}

	if _, _, err := runExportCmd(t, exportOpts{force: true, keep: true}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ex = decodeExamples(t, string(data))
	if len(ex) != 1 || len(ex[0].Messages) != 4 {
		t.Fatalf("with --keep-tools: %+v", ex)
	}
	m := ex[0].Messages
	if len(m[1].ToolCalls) != 1 || m[1].ToolCalls[0].Function.Name != "list_dir" ||
		m[2].Role != "tool" || m[2].ToolCallID != "c1" || m[2].Content != "a.txt\nb.txt" {
		t.Errorf("tool exchange = %+v", m)
	}
}

func TestExportCmdNothingToExport(t *testing.T) {
	agentSandbox(t)
	_, _, err := runExportCmd(t, exportOpts{})
	if err == nil || !strings.Contains(err.Error(), "nothing to export") {
		t.Fatalf("err = %v, want nothing to export", err)
	}
	if !strings.Contains(err.Error(), "lt ask --session") {
		t.Errorf("the error does not say where sessions come from: %v", err)
	}
}

func TestExportCmdStripsAndRedacts(t *testing.T) {
	agentSandbox(t)
	userMsg := repoMapOpen + "main.go: func Add(a, b int) int\n" + repoMapClose +
		"My password=hunter2secret123, what is the capital of France?"
	seedSession(t, "alpha",
		client.ChatMessage{Role: "user", Content: userMsg},
		client.ChatMessage{Role: "assistant", Content: "The capital of France is Paris. Please change that password soon."},
	)

	_, log, err := runExportCmd(t, exportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "repository_map") || strings.Contains(text, "hunter2secret123") {
		t.Errorf("the file still carries the map or the secret: %s", text)
	}
	ex := decodeExamples(t, text)
	if len(ex) != 1 {
		t.Fatalf("%d examples, want 1", len(ex))
	}
	// The redactor takes the comma into the secret's value, so it goes too.
	want := "My password=[redacted] what is the capital of France?"
	if ex[0].Messages[0].Content != want {
		t.Errorf("user content = %q, want %q", ex[0].Messages[0].Content, want)
	}
	if !strings.Contains(log, "secrets redacted: 1") {
		t.Errorf("stderr = %q, want one redaction counted", log)
	}
}

func TestExportCmdDropsDuplicates(t *testing.T) {
	agentSandbox(t)
	msgs := []client.ChatMessage{
		{Role: "user", Content: "What time is it in Tokyo right now?"},
		{Role: "assistant", Content: "Tokyo is nine hours ahead of UTC, so check a world clock for the exact time."},
	}
	seedSession(t, "dup-a", msgs...)
	seedSession(t, "dup-b", msgs...)

	_, log, err := runExportCmd(t, exportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("lt-dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ex := decodeExamples(t, string(data))
	if len(ex) != 1 {
		t.Fatalf("%d examples, want the duplicate dropped", len(ex))
	}
	if !strings.Contains(log, "conversations scanned: 2") || !strings.Contains(log, "duplicate examples dropped: 1") {
		t.Errorf("stderr = %q", log)
	}
}
