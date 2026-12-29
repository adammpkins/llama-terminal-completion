package bench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
)

// ScriptedServer returns an httptest server that serves canned chat-completion
// responses in sequence. Each POST to /chat/completions receives the next
// response; extra requests get a 500 error. This mirrors the pattern used in
// internal/agent/agent_test.go.
func ScriptedServer(responses []string) *httptest.Server {
	var i int64
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		idx := int(atomic.AddInt64(&i, 1)) - 1
		if idx >= len(responses) {
			http.Error(w, "no more responses", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responses[idx]))
	}))
}

// ToolCallResp builds a chat completion response containing a single tool call
// with the given id, name, and JSON-encoded arguments string.
func ToolCallResp(id, name, args string) string {
	b, _ := json.Marshal(args)
	return `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"",` +
		`"tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(b) + `}}]}}]}`
}

// FinalResp builds a chat completion response with final assistant content
// and finish_reason "stop".
func FinalResp(content string) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(b) + `}}]}`
}

// MalformedJSONResp builds a tool call response where the arguments string is
// intentionally invalid JSON (trailing comma), exercising the agent's
// malformed-argument error path.
func MalformedJSONResp(id, name string) string {
	return ToolCallResp(id, name, `{"path":"x",}`)
}

// UnknownToolResp builds a tool call response invoking a tool name that is not
// registered, exercising the agent's unknown-tool rejection path.
func UnknownToolResp(id string) string {
	return ToolCallResp(id, "nonexistent_tool", `{"query":"test"}`)
}

// LoopToolResp is an alias for ToolCallResp used to clarify intent when
// scripting a model that never converges (always returns a tool call).
func LoopToolResp(id, name, args string) string {
	return ToolCallResp(id, name, args)
}
