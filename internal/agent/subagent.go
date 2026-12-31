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

// Parameters implements tools.Tool. Without configured models it is exactly
// the plain task/write schema; with them it adds an optional model property
// whose enum lists the option names and whose description pairs each name
// with its good-for hint.
func (d *delegateTool) Parameters() json.RawMessage {
	if len(d.parent.Models) == 0 {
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
	names := make([]string, 0, len(d.parent.Models))
	hints := make([]string, 0, len(d.parent.Models))
	for _, m := range d.parent.Models {
		names = append(names, m.Name)
		if m.GoodFor == "" {
			hints = append(hints, m.Name)
		} else {
			hints = append(hints, m.Name+": "+m.GoodFor)
		}
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"task": map[string]any{
				"type":        "string",
				"description": "A complete, self-contained instruction for the subagent. It sees nothing else, so include all context it needs.",
			},
			"write": map[string]any{
				"type":        "boolean",
				"description": "Allow the subagent to change files and run commands. Defaults to false (read-only). Each write or command is still confirmed individually.",
			},
			"model": map[string]any{
				"type":        "string",
				"enum":        names,
				"description": "Choose the model the subagent runs on: " + strings.Join(hints, "; ") + ". Leave it out to use the current model.",
			},
		},
		"required":             []string{"task"},
		"additionalProperties": false,
	}
	b, err := json.Marshal(schema)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// Risk implements tools.Tool. Delegation itself has no direct side effects;
// the spawned subagent's write/exec tools go through the shared Confirm gate.
func (d *delegateTool) Risk() tools.RiskLevel { return tools.RiskRead }

// Execute implements tools.Tool. It spawns a fresh subagent scoped to the
// given task, forwards only tool events and audit rows (labelled "subagent",
// or "subagent:<name>" for a pinned model), folds the subagent's metrics into
// the parent, and returns the subagent's final report (truncated to 16 KiB)
// as the tool result.
func (d *delegateTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Task  string `json:"task"`
		Write bool   `json:"write"`
		Model string `json:"model"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &p); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if strings.TrimSpace(p.Task) == "" {
		return "", errors.New("delegate_task: task must not be blank")
	}

	// Resolve the pin before holding anything: an unknown name is an error
	// and no subagent runs.
	var opt *ModelOption
	if p.Model != "" {
		if len(d.parent.Models) == 0 {
			return "", errors.New("delegate_task: no models are configured for pinning")
		}
		opt = findModelOption(d.parent.Models, p.Model)
		if opt == nil {
			return "", fmt.Errorf("delegate_task: unknown model %q; the available models are: %s", p.Model, modelNames(d.parent.Models))
		}
		if opt.Client == nil {
			return "", fmt.Errorf("delegate_task: model %q has no client", opt.Name)
		}
	}

	// Hold the subagent's model for its whole run; the parent's own model is
	// held by nobody meanwhile. A failed acquire runs nothing.
	release := func() {}
	if d.parent.Acquire != nil {
		name := ""
		if opt != nil {
			name = opt.Name
		}
		rel, err := d.parent.Acquire(ctx, name)
		if err != nil {
			if name == "" {
				return "", fmt.Errorf("delegate_task: acquiring the current model: %w", err)
			}
			return "", fmt.Errorf("delegate_task: acquiring model %q: %w", name, err)
		}
		release = rel
	}
	defer release()

	// Read the parent's seams at call time: frontends replace Emit, Audit and
	// Registry between turns, and the subagent must follow the current ones.
	emit := d.parent.Emit
	audit := d.parent.Audit

	registry := d.parent.Registry.Without(delegateToolName)
	if !p.Write {
		registry = registry.ReadOnly()
	}

	var sub *Agent
	subClient := d.parent.Client
	contextWindow := d.parent.ContextWindow
	windowFunc := d.parent.WindowFunc
	maxTokens := d.parent.MaxTokens
	label := subagentLabel
	if opt != nil {
		label = subagentLabel + ":" + opt.Name
		subClient = opt.Client
		contextWindow = opt.ContextWindow
		// A pinned model discovers its window through its own client, never
		// through the parent's WindowFunc.
		windowFunc = func(ctx context.Context) int {
			window := opt.Client.DiscoverContextWindow(ctx)
			if window > 0 && opt.AnswerLimit != nil {
				sub.MaxTokens = opt.AnswerLimit(window)
			}
			return window
		}
		if opt.MaxTokens > 0 {
			maxTokens = opt.MaxTokens
		}
	}

	maxIterations := d.parent.MaxIterations
	if maxIterations <= 0 {
		maxIterations = SubagentMaxIterations
	}

	sub = &Agent{
		Client:         subClient,
		Registry:       registry,
		MaxIterations:  maxIterations,
		MaxTokens:      maxTokens,
		RetryCutAnswer: d.parent.RetryCutAnswer,
		ContextWindow:  contextWindow,
		WindowFunc:     windowFunc,
		Temperature:    d.parent.Temperature,
		SystemPrompt:   subagentSystemPrompt,
		Dir:            d.parent.Dir,
		Confirm:        d.parent.Confirm,
		Review:         d.parent.Review,
		PreTool:        d.parent.PreTool,
		PostTool:       d.parent.PostTool,
		Stream:         false,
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
			e.Agent = label
			emit(e)
		},
		Audit: func(e AuditEntry) {
			if audit == nil {
				return
			}
			if e.Tool == "task_metrics" {
				if opt == nil {
					return // the parent's row covers it: same model
				}
				e.Tool = "subagent_metrics"
			}
			e.Agent = label
			audit(e)
		},
	}

	report, err := sub.Run(ctx, p.Task)
	// Fold the subagent's usage into the parent's totals even when it failed,
	// so the turn's cost accounting stays honest.
	d.parent.Metrics.add(sub.Metrics, 1)
	if opt != nil {
		d.parent.pinned.add(sub.Metrics, 1)
	}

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

// findModelOption returns the option whose Name matches name without regard
// to case, or nil when no option does.
func findModelOption(models []ModelOption, name string) *ModelOption {
	for i := range models {
		if strings.EqualFold(models[i].Name, name) {
			return &models[i]
		}
	}
	return nil
}

// modelNames joins the configured option names for an error message.
func modelNames(models []ModelOption) string {
	names := make([]string, 0, len(models))
	for _, m := range models {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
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
