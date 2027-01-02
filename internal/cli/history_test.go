package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

func TestSaveAndLoadHistory(t *testing.T) {
	// Create a temp directory and mock userConfigDirFunc
	tmpDir := t.TempDir()
	origConfigDirFunc := userConfigDirFunc
	userConfigDirFunc = func() (string, error) {
		return tmpDir, nil
	}
	defer func() {
		userConfigDirFunc = origConfigDirFunc
	}()

	// Create test messages
	messages := []client.ChatMessage{
		{Role: "system", Content: "You are helpful."},
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi there!"},
	}

	// Save history
	err := saveHistory(messages, "test-model")
	if err != nil {
		t.Fatalf("saveHistory failed: %v", err)
	}

	// Load history
	history, err := loadHistory()
	if err != nil {
		t.Fatalf("loadHistory failed: %v", err)
	}

	if len(history) != 1 {
		t.Fatalf("Expected 1 entry, got %d", len(history))
	}

	entry := history[0]
	if entry.Model != "test-model" {
		t.Errorf("Expected model test-model, got %s", entry.Model)
	}
	if len(entry.Messages) != 3 {
		t.Errorf("Expected 3 messages, got %d", len(entry.Messages))
	}
	if entry.Messages[1].Content != "Hello" {
		t.Errorf("Expected user message 'Hello', got %s", entry.Messages[1].Content)
	}
}

func TestLoadHistoryEmpty(t *testing.T) {
	// Create a temp directory with no history and mock userConfigDirFunc
	tmpDir := t.TempDir()
	origConfigDirFunc := userConfigDirFunc
	userConfigDirFunc = func() (string, error) {
		return tmpDir, nil
	}
	defer func() {
		userConfigDirFunc = origConfigDirFunc
	}()

	history, err := loadHistory()
	if err != nil {
		t.Fatalf("loadHistory failed on empty: %v", err)
	}

	if len(history) != 0 {
		t.Errorf("Expected empty history, got %d entries", len(history))
	}
}

func TestLoadHistoryMalformedJSON(t *testing.T) {
	// Write malformed JSON to the actual history path
	historyPath := getHistoryPath()

	// Create dir if needed
	_ = os.MkdirAll(filepath.Dir(historyPath), 0755)

	// Backup existing if any
	origData, _ := os.ReadFile(historyPath)
	defer func() {
		if len(origData) > 0 {
			_ = os.WriteFile(historyPath, origData, 0644)
		} else {
			_ = os.Remove(historyPath)
		}
	}()

	// Write malformed JSON
	_ = os.WriteFile(historyPath, []byte("not valid json"), 0644)

	_, err := loadHistory()
	if err == nil {
		t.Error("Expected error for malformed JSON")
	}
}

func TestHistoryLimit(t *testing.T) {
	tmpDir := t.TempDir()
	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	messages := []client.ChatMessage{
		{Role: "user", Content: "Test"},
	}

	// Save more than 100 entries
	for i := 0; i < 105; i++ {
		err := saveHistory(messages, "model")
		if err != nil {
			t.Fatalf("saveHistory failed: %v", err)
		}
	}

	history, err := loadHistory()
	if err != nil {
		t.Fatalf("loadHistory failed: %v", err)
	}

	// Should be capped at 100
	if len(history) > 100 {
		t.Errorf("Expected max 100 entries, got %d", len(history))
	}
}

func TestHistoryTimestamp(t *testing.T) {
	tmpDir := t.TempDir()
	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	before := time.Now()

	messages := []client.ChatMessage{
		{Role: "user", Content: "Test"},
	}
	_ = saveHistory(messages, "model")

	after := time.Now()

	history, _ := loadHistory()
	if len(history) == 0 {
		t.Fatal("Expected at least one entry")
	}

	ts := history[0].Timestamp
	if ts.Before(before) || ts.After(after) {
		t.Errorf("Timestamp %v not in expected range [%v, %v]", ts, before, after)
	}
}

func TestGetHistoryPath(t *testing.T) {
	path := getHistoryPath()

	if path == "" {
		t.Error("Expected non-empty history path")
	}

	// Should end with history.json or .lt_history.json
	base := filepath.Base(path)
	if base != "history.json" && base != ".lt_history.json" {
		t.Errorf("Unexpected history filename: %s", base)
	}
}

func TestGetHistoryPathConfigDir(t *testing.T) {
	origConfigDir := userConfigDirFunc
	origHomeDir := userHomeDirFunc
	defer func() {
		userConfigDirFunc = origConfigDir
		userHomeDirFunc = origHomeDir
	}()

	userConfigDirFunc = func() (string, error) {
		return "/mock/config", nil
	}

	path := getHistoryPath()
	expected := filepath.Join("/mock/config", "lt", "history.json")
	if path != expected {
		t.Errorf("Expected %s, got %s", expected, path)
	}
}

func TestGetHistoryPathFallbackToHome(t *testing.T) {
	origConfigDir := userConfigDirFunc
	origHomeDir := userHomeDirFunc
	defer func() {
		userConfigDirFunc = origConfigDir
		userHomeDirFunc = origHomeDir
	}()

	userConfigDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}
	userHomeDirFunc = func() (string, error) {
		return "/mock/home", nil
	}

	path := getHistoryPath()
	expected := filepath.Join("/mock/home", ".lt_history.json")
	if path != expected {
		t.Errorf("Expected %s, got %s", expected, path)
	}
}

func TestGetHistoryPathFallbackToLocal(t *testing.T) {
	origConfigDir := userConfigDirFunc
	origHomeDir := userHomeDirFunc
	defer func() {
		userConfigDirFunc = origConfigDir
		userHomeDirFunc = origHomeDir
	}()

	userConfigDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}
	userHomeDirFunc = func() (string, error) {
		return "", os.ErrNotExist
	}

	path := getHistoryPath()
	if path != ".lt_history.json" {
		t.Errorf("Expected .lt_history.json, got %s", path)
	}
}

func TestSaveHistoryMkdirError(t *testing.T) {
	origMkdir := mkdirAllFunc
	defer func() { mkdirAllFunc = origMkdir }()

	mkdirAllFunc = func(path string, perm os.FileMode) error {
		return fmt.Errorf("permission denied")
	}

	messages := []client.ChatMessage{
		{Role: "user", Content: "test"},
	}

	err := saveHistory(messages, "test-model")
	if err == nil {
		t.Error("Expected error when MkdirAll fails")
	}
	if err.Error() != "permission denied" {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestSaveHistoryWriteError(t *testing.T) {
	origWrite := writeFileFunc
	defer func() { writeFileFunc = origWrite }()

	writeFileFunc = func(name string, data []byte, perm os.FileMode) error {
		return fmt.Errorf("disk full")
	}

	messages := []client.ChatMessage{
		{Role: "user", Content: "test"},
	}

	err := saveHistory(messages, "test-model")
	if err == nil {
		t.Error("Expected error when WriteFile fails")
	}
	if err.Error() != "disk full" {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestSaveHistorySuccess(t *testing.T) {
	origMkdir := mkdirAllFunc
	origWrite := writeFileFunc
	defer func() {
		mkdirAllFunc = origMkdir
		writeFileFunc = origWrite
	}()

	mkdirAllFunc = func(path string, perm os.FileMode) error {
		return nil
	}
	var savedData []byte
	writeFileFunc = func(name string, data []byte, perm os.FileMode) error {
		savedData = data
		return nil
	}

	messages := []client.ChatMessage{
		{Role: "user", Content: "test question"},
		{Role: "assistant", Content: "test answer"},
	}

	err := saveHistory(messages, "test-model")
	if err != nil {
		t.Fatalf("saveHistory failed: %v", err)
	}

	if len(savedData) == 0 {
		t.Error("No data was written")
	}
}

func TestHistoryShowCommand(t *testing.T) {
	setupDir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		orig := conversationsConfigDirFunc
		conversationsConfigDirFunc = func() (string, error) { return dir, nil }
		t.Cleanup(func() { conversationsConfigDirFunc = orig })
		return dir
	}
	runShow := func(t *testing.T, id string) (string, error) {
		t.Helper()
		var buf bytes.Buffer
		historyShowCmd.SetOut(&buf)
		t.Cleanup(func() { historyShowCmd.SetOut(nil) })
		err := historyShowCmd.RunE(historyShowCmd, []string{id})
		return buf.String(), err
	}

	t.Run("shows metadata and visible messages without system prompt", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		updated := time.Date(2026, 12, 29, 14, 30, 0, 0, time.UTC)
		conv := Conversation{
			ID:        "2026-12-29_143000",
			Title:     "Explain Go interfaces",
			CreatedAt: updated.Add(-10 * time.Minute),
			UpdatedAt: updated,
			Model:     "qwen3.5",
			Messages: []client.ChatMessage{
				{Role: "system", Content: "Secret system prompt"},
				{Role: "user", Content: repoMapOpen + "map data" + repoMapClose + "How do interfaces work?"},
				{Role: "assistant", Content: "Interfaces are satisfied implicitly."},
			},
		}
		data, err := json.Marshal(conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, conv.ID+"_test.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}

		out, err := runShow(t, conv.ID)
		if err != nil {
			t.Fatalf("history show failed: %v", err)
		}
		for _, want := range []string{
			"Title: Explain Go interfaces",
			"Date:  " + updated.Local().Format("2006-01-02 15:04"),
			"Model: qwen3.5",
			"[user]\nHow do interfaces work?",
			"[assistant]\nInterfaces are satisfied implicitly.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		for _, unwanted := range []string{"Secret system prompt", "map data", repoMapOpen} {
			if strings.Contains(out, unwanted) {
				t.Errorf("output should not contain %q:\n%s", unwanted, out)
			}
		}
	})

	t.Run("errors for unknown id with or without conversations dir", func(t *testing.T) {
		for _, makeDir := range []bool{false, true} {
			dir := setupDir(t)
			if makeDir {
				if err := os.MkdirAll(filepath.Join(dir, "lt", "conversations"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := runShow(t, "missing-id"); err == nil || !strings.Contains(err.Error(), "conversation not found: missing-id") {
				t.Errorf("makeDir=%v: got err=%v, want conversation not found", makeDir, err)
			}
		}
	})

	t.Run("rejects empty id and invalid arg counts", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, "2026-12-29_143000_chat.json"), []byte(`{"id":"2026-12-29_143000","title":"chat"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"", "   "} {
			if _, err := runShow(t, id); err == nil || !strings.Contains(err.Error(), "conversation ID cannot be empty") {
				t.Errorf("id=%q: got err=%v, want empty ID error", id, err)
			}
		}
		for _, args := range [][]string{{}, {"a", "b"}} {
			if err := historyShowCmd.Args(historyShowCmd, args); err == nil {
				t.Errorf("expected arg error for %v", args)
			}
		}
	})

	t.Run("falls back to created time when updated time is zero", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		created := time.Date(2026, 12, 28, 9, 15, 0, 0, time.UTC)
		conv := Conversation{
			ID:        "2026-12-28_091500",
			CreatedAt: created,
			Messages:  []client.ChatMessage{{Role: "user", Content: "hi"}},
		}
		data, err := json.Marshal(conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, conv.ID+"_hi.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runShow(t, conv.ID)
		if err != nil {
			t.Fatalf("history show failed: %v", err)
		}
		wantDate := "Date:  " + created.Local().Format("2006-01-02 15:04")
		if !strings.Contains(out, wantDate) {
			t.Errorf("output missing %q:\n%s", wantDate, out)
		}
	})

	t.Run("sanitizes terminal escape sequences in title model role message and tool names", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		hostile := func(label string) string {
			return label + " \x1b]52;c;ZXZpbA==\a\x1b[8m\u009b2J\u202eend"
		}
		conv := Conversation{
			ID:    "2026-12-30_120000",
			Title: hostile("title"),
			Model: hostile("model"),
			Messages: []client.ChatMessage{
				{Role: hostile("user"), Content: hostile("message")},
				{
					Role: "assistant",
					ToolCalls: []client.ToolCall{
						{ID: "1", Type: "function", Function: client.FunctionCall{Name: hostile("read_file")}},
					},
				},
			},
		}
		data, err := json.Marshal(conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, conv.ID+"_hostile.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runShow(t, conv.ID)
		if err != nil {
			t.Fatalf("history show failed: %v", err)
		}
		for _, want := range []string{"title", "model", "user", "message", "read_file"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if i := strings.IndexAny(out, "\x1b\a\u009b\u202e"); i >= 0 {
			t.Errorf("output contains unsafe terminal sequence %q:\n%q", out[i:], out)
		}
	})

	t.Run("handles exact unique and ambiguous id prefixes", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeConv := func(id, title, msg string) {
			t.Helper()
			data, err := json.Marshal(Conversation{
				ID:       id,
				Title:    title,
				Messages: []client.ChatMessage{{Role: "user", Content: msg}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(convDir, id+"_"+title+".json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeConv("2026-12-29_101500", "first", "msg-first")
		writeConv("2026-12-30_090000", "second", "msg-second")
		writeConv("2026-12-30_090000-2", "third", "msg-third")

		// Exact match wins even when another ID shares it as a prefix.
		out, err := runShow(t, "2026-12-30_090000")
		if err != nil {
			t.Fatalf("exact match failed: %v", err)
		}
		if !strings.Contains(out, "msg-second") || strings.Contains(out, "msg-third") {
			t.Errorf("exact match returned wrong chat:\n%s", out)
		}

		// Unique prefix resolves cleanly.
		out, err = runShow(t, "2026-12-29")
		if err != nil {
			t.Fatalf("unique prefix failed: %v", err)
		}
		if !strings.Contains(out, "msg-first") {
			t.Errorf("unique prefix returned wrong chat:\n%s", out)
		}

		// Ambiguous prefix returns an error listing the matching conversations.
		_, err = runShow(t, "2026-12-30")
		if err == nil {
			t.Fatal("expected error for ambiguous prefix")
		}
		for _, want := range []string{"2026-12-30_090000", "second", "2026-12-30_090000-2", "third"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("ambiguous error missing %q: %v", want, err)
			}
		}
	})

	t.Run("shows tool call names and image placeholders instead of empty blocks", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		conv := Conversation{
			ID:    "2026-12-30_150000",
			Title: "Agent chat",
			Agent: true,
			Messages: []client.ChatMessage{
				{
					Role: "user",
					Parts: []client.ContentPart{
						{Type: "image_url", ImageURL: &client.ImageURL{URL: "data:image/png;base64,AAAA"}},
					},
				},
				{
					Role: "assistant",
					ToolCalls: []client.ToolCall{
						{ID: "1", Type: "function", Function: client.FunctionCall{Name: "read_file"}},
						{ID: "2", Type: "function", Function: client.FunctionCall{Name: "grep"}},
					},
				},
				{
					Role: "user",
					Parts: []client.ContentPart{
						{Type: "text", Text: "What is in this screenshot?"},
						{Type: "image_url", ImageURL: &client.ImageURL{URL: "https://example.com/pic.png"}},
					},
				},
				{
					Role:    "assistant",
					Content: "Checking now.",
					ToolCalls: []client.ToolCall{
						{ID: "3", Type: "function", Function: client.FunctionCall{Name: "list_dir"}},
					},
				},
			},
		}
		data, err := json.Marshal(conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, conv.ID+"_agent.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}

		out, err := runShow(t, conv.ID)
		if err != nil {
			t.Fatalf("history show failed: %v", err)
		}
		for _, want := range []string{
			"[user]\n[image]",
			"[assistant]\n[tool calls: read_file, grep]",
			"[user]\nWhat is in this screenshot?\n[image]",
			"[assistant]\nChecking now.\n[tool call: list_dir]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("runs through rootCmd", func(t *testing.T) {
		dir := setupDir(t)
		convDir := filepath.Join(dir, "lt", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		conv := Conversation{
			ID:       "2026-12-30_160000",
			Title:    "Root command test",
			Messages: []client.ChatMessage{{Role: "user", Content: "via rootCmd"}},
		}
		data, err := json.Marshal(conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, conv.ID+"_root.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		rootCmd.SetOut(&buf)
		rootCmd.SetErr(&buf)
		rootCmd.SetArgs([]string{"history", "show", conv.ID})
		t.Cleanup(func() {
			rootCmd.SetOut(nil)
			rootCmd.SetErr(nil)
			rootCmd.SetArgs(nil)
		})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("rootCmd history show failed: %v\n%s", err, buf.String())
		}
		if !strings.Contains(buf.String(), "via rootCmd") {
			t.Errorf("rootCmd output missing message:\n%s", buf.String())
		}
	})
}

func TestHistoryListHints(t *testing.T) {
	dir := t.TempDir()
	orig := conversationsConfigDirFunc
	conversationsConfigDirFunc = func() (string, error) { return dir, nil }
	t.Cleanup(func() { conversationsConfigDirFunc = orig })

	if err := saveConversation(&Conversation{
		Title:    "hint test",
		Model:    "qwen3.5",
		Messages: []client.ChatMessage{{Role: "user", Content: "hello"}},
	}); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := historyListCmd.RunE(historyListCmd, nil); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{
		"Resume with: lt chat --resume (agent chats: lt chat --agent --resume)",
		"Show with:   lt history show <id>",
		"Delete with: lt history delete <id>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("history list output missing %q:\n%s", want, out)
		}
	}
}
