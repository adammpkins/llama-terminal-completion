package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
)

// runCommandTool executes a shell command and returns its combined output.
// It routes through shellrun so dangerous-command detection is shared with the
// `cmd` CLI command; the agent loop confirms RiskExec tools before calling.
type runCommandTool struct{ ws *Workspace }

func (t *runCommandTool) Name() string { return "run_command" }
func (t *runCommandTool) Description() string {
	return "Run a shell command and return its combined stdout and stderr. The shell is " + shellrun.Describe(t.ws.Shell) + ". Long output is shortened in the middle."
}
func (t *runCommandTool) Risk() RiskLevel { return RiskExec }
func (t *runCommandTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"command": {"type": "string", "description": "The shell command to execute."},
			"timeout_s": {"type": "integer", "description": "Seconds until the command is stopped; default 120, at most 600."}
		},
		"required": ["command"]
	}`)
}

func (t *runCommandTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Command  string `json:"command"`
		TimeoutS int    `json:"timeout_s"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	if a.Command == "" {
		return "", fmt.Errorf("command is required")
	}
	if a.TimeoutS < 0 {
		return "", fmt.Errorf("timeout_s must not be negative")
	}
	// The timeout is this tool's own limit, distinct from the caller's context.
	deadline, stop := context.WithTimeout(ctx, t.ws.commandTimeout(a.TimeoutS))
	defer stop()
	out, err := shellrun.RunCaptureIn(deadline, t.ws.Root, a.Command, t.ws.Shell)
	out = t.ws.truncateMiddle(out)
	if note := shellrun.SlashNote(a.Command, t.ws.Shell); note != "" {
		out = strings.TrimRight(out, "\n") + "\n" + note
	}
	if err != nil {
		// Only our own deadline produces the timeout message.
		if deadline.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			err = fmt.Errorf("the command was stopped after %s; pass a larger timeout_s if it needs longer, and do not start servers or other programs that never end", t.ws.commandTimeout(a.TimeoutS).Round(time.Second))
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			err = errors.New("the user stopped the command before it was finished")
		}
		// Return the output alongside the error message so the model can react.
		if out != "" {
			return out, err
		}
		return "", err
	}
	if out == "" {
		out = "(command produced no output)"
	}
	return out, nil
}
