package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTodoWriteTool(t *testing.T) {
	// Setup temp config dir
	tmpDir := t.TempDir()
	oldFunc := userConfigDirFunc
	userConfigDirFunc = func() (string, error) { return tmpDir, nil }
	defer func() { userConfigDirFunc = oldFunc }()

	tool := &todoTool{}

	t.Run("valid write", func(t *testing.T) {
		args := json.RawMessage(`{
			"todos": [
				{"content": "Task 1", "status": "completed"},
				{"content": "Task 2", "status": "in_progress"},
				{"content": "Task 3", "status": "pending"},
				{"content": "Task 4", "status": "pending"}
			]
		}`)
		out, err := tool.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := "ok: 4 todos (1 completed, 1 in progress, 2 pending)"
		if out != want {
			t.Errorf("got %q, want %q", out, want)
		}

		// Verify file exists and has correct shape
		todoPath := filepath.Join(tmpDir, "lt", "todos.json")
		data, err := os.ReadFile(todoPath)
		if err != nil {
			t.Fatalf("todo file not found: %v", err)
		}

		var tf todoFile
		if err := json.Unmarshal(data, &tf); err != nil {
			t.Fatalf("invalid JSON in todo file: %v", err)
		}
		if len(tf.Todos) != 4 || tf.UpdatedAt == "" {
			t.Errorf("todo file content incorrect: %+v", tf)
		}
	})

	t.Run("full replacement", func(t *testing.T) {
		args := json.RawMessage(`{
			"todos": [
				{"content": "New Task", "status": "pending"}
			]
		}`)
		_, err := tool.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		todoPath := filepath.Join(tmpDir, "lt", "todos.json")
		data, _ := os.ReadFile(todoPath)
		var tf todoFile
		if err := json.Unmarshal(data, &tf); err != nil {
			t.Fatalf("failed to unmarshal: %v", err)
		}
		if len(tf.Todos) != 1 || tf.Todos[0].Content != "New Task" {
			t.Errorf("expected replacement, got %d items: %+v", len(tf.Todos), tf.Todos)
		}
	})

	t.Run("invalid status", func(t *testing.T) {
		args := json.RawMessage(`{
			"todos": [
				{"content": "Bad Status", "status": "unknown"}
			]
		}`)
		_, err := tool.Execute(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "invalid status") {
			t.Errorf("expected invalid status error, got %v", err)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		args := json.RawMessage(`{"todos": []}`)
		_, err := tool.Execute(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
			t.Errorf("expected empty list error, got %v", err)
		}
	})

	t.Run("empty content", func(t *testing.T) {
		args := json.RawMessage(`{
			"todos": [
				{"content": "  ", "status": "pending"}
			]
		}`)
		_, err := tool.Execute(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "content cannot be empty") {
			t.Errorf("expected empty content error, got %v", err)
		}
	})

	t.Run("atomic write check", func(t *testing.T) {
		// We can't easily force a failure mid-rename on all platforms,
		// but we can check that no .tmp files are left after success.
		args := json.RawMessage(`{"todos": [{"content": "Atomic", "status": "pending"}]}`)
		if _, err := tool.Execute(context.Background(), args); err != nil {
			t.Fatalf("execute failed: %v", err)
		}

		entries, _ := os.ReadDir(filepath.Join(tmpDir, "lt"))
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tmp") {
				t.Errorf("found leftover temp file: %s", e.Name())
			}
		}
	})

	t.Run("risk level", func(t *testing.T) {
		if tool.Risk() != RiskRead {
			t.Errorf("expected RiskRead, got %v", tool.Risk())
		}
	})
}
