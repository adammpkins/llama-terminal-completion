package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// Tools returns the agent-facing tools backed by s: remember (store a note)
// and recall (look notes up). Both are RiskRead on purpose: they only write
// to the user's config folder, never to the project, so they need no
// confirmation.
func Tools(s *Store) []tools.Tool {
	return []tools.Tool{rememberTool{s: s}, recallTool{s: s}}
}

// rememberTool lets the model save a decision, durable fact or fix.
type rememberTool struct {
	s *Store
}

func (t rememberTool) Name() string { return "remember" }

func (t rememberTool) Description() string {
	return "Save a note about this project that should survive between sessions. " +
		"Save only decisions (and why), durable facts and fixes; skip trivia and " +
		"anything temporary. Never save secrets, tokens or credentials: they are " +
		"redacted, but do not rely on that. Kinds: decision, fact, task, session, fix."
}

func (t rememberTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"kind": {
				"type": "string",
				"enum": ["decision", "fact", "task", "session", "fix"],
				"description": "What kind of note this is."
			},
			"text": {
				"type": "string",
				"description": "The note, one or two sentences. Required and non-empty."
			}
		},
		"required": ["kind", "text"]
	}`)
}

func (t rememberTool) Risk() tools.RiskLevel { return tools.RiskRead }

func (t rememberTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Kind Kind   `json:"kind"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	e, isNew, err := t.s.Add(a.Kind, a.Text, "agent")
	if err != nil {
		return "", err
	}
	if isNew {
		return "remembered " + e.ID, nil
	}
	return "already known " + e.ID, nil
}

// recallTool lets the model look up saved notes.
type recallTool struct {
	s *Store
}

func (t recallTool) Name() string { return "recall" }

func (t recallTool) Description() string {
	return "Search the notes saved about this project in earlier sessions. " +
		"Returns the best matching notes; notes may be out of date, check before relying on them."
}

func (t recallTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "Words to search the notes for. Required."
			}
		},
		"required": ["query"]
	}`)
}

func (t recallTool) Risk() tools.RiskLevel { return tools.RiskRead }

func (t recallTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	hits := t.s.Search(a.Query, 8)
	if len(hits) == 0 {
		return "no notes match " + a.Query, nil
	}
	out := make([]string, 0, len(hits))
	for _, e := range hits {
		out = append(out, fmt.Sprintf("- [%s] %s", e.Kind, e.Text))
	}
	return strings.Join(out, "\n"), nil
}
