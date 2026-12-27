// Package agent: subagent.go provides the delegate_task tool, which spawns a
// bounded subagent to handle a self-contained side task and feeds its final
// report back as the tool result.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// delegateToolName is the registered name of the delegation tool.
const delegateToolName = "delegate_task"

// subagentLabel marks events and audit rows produced by a delegated subagent.
const subagentLabel = "subagent"

// maxReportBytes bounds the size of the report a subagent hands back to its
// parent.
const maxReportBytes = 16 * 1024

// subagentSystemPrompt tells the subagent its role and reporting contract.
const subagentSystemPrompt = `You are a subagent working on behalf of another agent. You can see only the task given to you; you have no other context. Do exactly that task and nothing else. When you are finished, stop calling tools and end with a complete, factual report: what you did, the file paths involved, commands run and their results, and anything you could not do or verify.`

// NewDelegateTool returns a tools.Tool that runs a bounded subagent for a
// self-contained side task and feeds its final report back as the tool
// result. The tool itself is RiskRead: it changes nothing directly, but the
// subagent it spawns uses the parent's Confirm gate, so each inner write or
// command is still confirmed on its own.
func NewDelegateTool(parent *Agent) tools.Tool {
	return &delegateTool{parent: parent}
}

// delegateTool implements tools.Tool for task delegation.
type delegateTool struct {
	parent *Agent
}

// Name implements tools.Tool.
func (d *delegateTool) Name() string { return delegateToolName }

// Description implements tools.Tool.
func (d *delegateTool) Description() string {
	return "Delegate a self-contained side investigation or subtask to a fresh subagent. Use it when the work would produce intermediate output that clutters this conversation (for example exploring many files or running a series of read-only checks). Not for a single tool call: call that tool directly instead. The subagent sees only the task text you give it, so make it complete and self-contained. It reports back a summary; you remain responsible for acting on it."
}

// Parameters implements tools.Tool.
func (d *delegateTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"task": {
				"type": "string",
				"description": "A complete, self-contained instruction for the subagent. It sees nothing else, so include all context it needs."
			},
			"write": {
				"type": "boolean",
				"description": "Allow the subagent to change files and run commands. Defaults to false (read-only). Each write or command is still confirmed individually."
			}
		},
		"required": ["task"],
		"additionalProperties": false
	}`)
}

// Risk implements tools.Tool. Delegation itself has no direct side effects;
// the spawned subagent's write/exec tools go through the shared Confirm gate.
func (d *delegateTool) Risk() tools.RiskLevel { return tools.RiskRead }

// Execute implements tools.Tool. It spawns a fresh subagent scoped to the
// given task, forwards only tool events and audit rows (labelled "subagent"),
// folds the subagent's metrics into the parent, and returns the subagent's
// final report (truncated to 16 KiB) as the tool result.
func (d *delegateTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Task  string `json:"task"`
		Write bool   `json:"write"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &p); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if strings.TrimSpace(p.Task) == "" {
		return "", errors.New("delegate_task: task must not be blank")
	}

	// Read the parent's seams at call time: frontends replace Emit, Audit and
	// Registry between turns, and the subagent must follow the current ones.
	emit := d.parent.Emit
	audit := d.parent.Audit

	registry := d.parent.Registry.Without(delegateToolName)
	if !p.Write {
		registry = registry.ReadOnly()
	}

	sub := &Agent{
		Client:            d.parent.Client,
		Registry:          registry,
		MaxIterations:     d.parent.MaxIterations,
		HardMaxIterations: d.parent.HardMaxIterations,
		MaxTokens:         d.parent.MaxTokens,
		ContextWindow:     d.parent.ContextWindow,
		WindowFunc:        d.parent.WindowFunc,
		Temperature:       d.parent.Temperature,
		SystemPrompt:      subagentSystemPrompt,
		Confirm:           d.parent.Confirm,
		PreTool:           d.parent.PreTool,
		PostTool:          d.parent.PostTool,
		Stream:            false,
		Emit: func(e Event) {
			if emit == nil {
				return
			}
			// Forward only tool events: the checkpoint for undo is taken when a
			// write tool is requested, and the parent must not render the
			// subagent's narration or bookkeeping.
			if e.Kind != EventToolRequested && e.Kind != EventToolResult {
				return
			}
			e.Agent = subagentLabel
			emit(e)
		},
		Audit: func(e AuditEntry) {
			if audit == nil {
				return
			}
			if e.Tool == "task_metrics" {
				return // one metrics row per parent turn, not per subagent
			}
			e.Agent = subagentLabel
			audit(e)
		},
	}

	report, err := sub.Run(ctx, p.Task)
	// Fold the subagent's usage into the parent's totals even when it failed,
	// so the turn's cost accounting stays honest.
	d.parent.Metrics.PromptTokens += sub.Metrics.PromptTokens
	d.parent.Metrics.CompletionTokens += sub.Metrics.CompletionTokens
	d.parent.Metrics.TotalTokens += sub.Metrics.TotalTokens
	d.parent.Metrics.DurationMs += sub.Metrics.DurationMs
	d.parent.Metrics.Cost += sub.Metrics.Cost

	if err != nil {
		// Return any partial report as output alongside the error so the
		// parent's executeToolCall can surface both.
		return truncateReport(report), fmt.Errorf("delegate_task failed: %w", err)
	}
	if strings.TrimSpace(report) == "" {
		return "", errors.New("delegate_task: subagent returned an empty report")
	}
	return truncateReport(report), nil
}

// truncateReport bounds a subagent report to maxReportBytes, cutting on a rune
// boundary and appending a marker.
func truncateReport(s string) string {
	if len(s) <= maxReportBytes {
		return s
	}
	cut := maxReportBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n\u2026 [report truncated]"
}
