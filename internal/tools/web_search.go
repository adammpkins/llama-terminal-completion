package tools

import (
    "context"
    "encoding/json"
    "fmt"
    "strings"

    "github.com/adammpkins/llama-terminal-completion/internal/search"
)

type webSearchTool struct {
    ws    *Workspace

}

func (t *webSearchTool) Name() string        { return "web_search" }
func (t *webSearchTool) Description() string { return "Search the web and return ranked title/url/snippet results. Uses a pluggable provider chain with caching and cooldowns." }
func (t *webSearchTool) Risk() RiskLevel     { return RiskRead }
func (t *webSearchTool) Parameters() json.RawMessage {
    return json.RawMessage(`{
        "type": "object",
        "properties": {
            "query": {"type": "string", "description": "Search query string."}
        },
        "required": ["query"]
    }`)
}

func (t *webSearchTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
    var a struct {
        Query string `json:"query"`
    }
    if err := decodeArgs(args, &a); err != nil {
        return "", err
    }
    if strings.TrimSpace(a.Query) == "" {
        return "", fmt.Errorf("query is required")
    }
    // Delegate to search package.
    out, err := search.Search(ctx, a.Query)
    if err != nil {
        return "", err
    }
    // Apply workspace truncation.
    return t.ws.truncate(out), nil
}
