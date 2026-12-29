package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var userConfigDirFunc = os.UserConfigDir

// todoTool allows the agent to maintain a lightweight task list persisted to disk.
// It is used for harness bookkeeping and does not modify the project workspace.
type todoTool struct{}

func (t *todoTool) Name() string { return "todo_write" }

func (t *todoTool) Description() string {
	return "Replace the entire task list with the current state. Use this at the start of multi-step work and after finishing each step. Statuses: pending, in_progress, completed. Keep the list to ~3-8 items."
}

func (t *todoTool) Risk() RiskLevel { return RiskRead }

func (t *todoTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"todos": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"content": {"type": "string", "description": "The task description. Required and non-empty."},
						"status": {
							"type": "string",
							"enum": ["pending", "in_progress", "completed"],
							"description": "The current status of the task."
						}
					},
					"required": ["content", "status"]
				}
			}
		},
		"required": ["todos"]
	}`)
}

type todoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type todoFile struct {
	UpdatedAt string     `json:"updated_at"`
	Todos     []todoItem `json:"todos"`
}

func (t *todoTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Todos []todoItem `json:"todos"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}

	if len(a.Todos) == 0 {
		return "", fmt.Errorf("todo list cannot be empty")
	}

	var completed, inProgress, pending int
	for i, item := range a.Todos {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			return "", fmt.Errorf("todo item %d: content cannot be empty", i)
		}

		switch item.Status {
		case "completed":
			completed++
		case "in_progress":
			inProgress++
		case "pending":
			pending++
		default:
			return "", fmt.Errorf("todo item %d: invalid status %q (must be pending, in_progress, or completed)", i, item.Status)
		}
	}

	configDir, err := userConfigDirFunc()
	if err != nil {
		return "", fmt.Errorf("failed to get user config dir: %w", err)
	}

	todoDir := filepath.Join(configDir, "lt")
	if err := os.MkdirAll(todoDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create todo directory: %w", err)
	}

	todoPath := filepath.Join(todoDir, "todos.json")
	data := todoFile{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Todos:     a.Todos,
	}

	encoded, err := json.MarshalIndent(data, "", "\t")
	if err != nil {
		return "", fmt.Errorf("failed to marshal todos: %w", err)
	}

	tmpFile := todoPath + ".tmp"
	if err := os.WriteFile(tmpFile, encoded, 0o644); err != nil {
		return "", fmt.Errorf("failed to write temp todo file: %w", err)
	}

	if err := os.Rename(tmpFile, todoPath); err != nil {
		_ = os.Remove(tmpFile)
		return "", fmt.Errorf("failed to commit todo file: %w", err)
	}

	return fmt.Sprintf("ok: %d todos (%d completed, %d in progress, %d pending)",
		len(a.Todos), completed, inProgress, pending), nil
}
