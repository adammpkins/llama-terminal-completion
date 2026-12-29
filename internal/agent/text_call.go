package agent

import (
	"encoding/json"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// textToolCall reports whether text is nothing but tool calls the model wrote
// as plain text instead of making them, and returns the name of the first
// call. Small models do this when they cannot make real calls; the loop asks
// once for the real call and fails the run if the text keeps coming.
func textToolCall(text string, reg *tools.Registry) (string, bool) {
	s := strings.TrimSpace(text)
	s = strings.TrimSpace(stripThinkBlock(s))
	s = strings.TrimSpace(stripCodeFence(s))
	if s == "" {
		return "", false
	}
	switch {
	case strings.HasPrefix(s, "<tool_call>"):
		return parseTaggedCalls(s, reg)
	case strings.HasPrefix(s, "<function="):
		return parseFunctionBlocks(s, reg)
	default:
		return jsonCalls(s, reg)
	}
}

// stripThinkBlock drops one leading thinking block, if the answer opens with
// one: the calls come after it. An unclosed block stays — it is thinking,
// not an answer.
func stripThinkBlock(s string) string {
	const open = "<think>"
	const close = "</think>"
	if !strings.HasPrefix(s, open) {
		return s
	}
	end := strings.Index(s, close)
	if end < 0 {
		return s
	}
	return s[end+len(close):]
}

// stripCodeFence drops one code fence that surrounds the whole answer.
func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	openEnd := strings.IndexByte(s, '\n')
	if openEnd < 0 {
		return s
	}
	body := strings.TrimRight(s[openEnd+1:], "\r\n")
	if !strings.HasSuffix(body, "```") {
		return s
	}
	return body[:len(body)-3]
}

// parseTaggedCalls accepts one or more tagged call blocks, the last one
// allowed to stay open, each holding a JSON call or a function block.
func parseTaggedCalls(s string, reg *tools.Registry) (string, bool) {
	const open = "<tool_call>"
	const close = "</tool_call>"
	first := ""
	for i := 0; ; i++ {
		if !strings.HasPrefix(s, open) {
			return "", false
		}
		inner := s[len(open):]
		rest := ""
		if end := strings.Index(inner, close); end >= 0 {
			inner, rest = inner[:end], inner[end+len(close):]
		}
		name, ok := callFromInner(inner, reg)
		if !ok {
			return "", false
		}
		if i == 0 {
			first = name
		}
		if rest = strings.TrimSpace(rest); rest == "" {
			return first, true
		}
		s = rest
	}
}

// callFromInner accepts the content of one tagged block: a JSON call or a
// function block, and nothing else.
func callFromInner(inner string, reg *tools.Registry) (string, bool) {
	inner = strings.TrimSpace(inner)
	if strings.HasPrefix(inner, "<function=") {
		name, rest, ok := functionBlock(inner)
		if !ok || strings.TrimSpace(rest) != "" {
			return "", false
		}
		return knownTool(name, reg)
	}
	return jsonCalls(inner, reg)
}

// parseFunctionBlocks accepts one or more function blocks back to back,
// whitespace between them allowed.
func parseFunctionBlocks(s string, reg *tools.Registry) (string, bool) {
	first := ""
	for i := 0; ; i++ {
		name, rest, ok := functionBlock(s)
		if !ok {
			return "", false
		}
		name, ok = knownTool(name, reg)
		if !ok {
			return "", false
		}
		if i == 0 {
			first = name
		}
		if s = strings.TrimSpace(rest); s == "" {
			return first, true
		}
	}
}

// functionBlock parses one function block at the start of s, returning the
// tool name and whatever follows the closing tag.
func functionBlock(s string) (name, rest string, ok bool) {
	const open = "<function="
	const close = "</function>"
	if !strings.HasPrefix(s, open) {
		return "", "", false
	}
	end := strings.Index(s, ">")
	if end <= len(open) {
		return "", "", false
	}
	name = s[len(open):end]
	after := s[end+1:]
	tail := strings.Index(after, close)
	if tail < 0 {
		return "", "", false
	}
	return name, after[tail+len(close):], true
}

// jsonCalls accepts one JSON call object or an array of them, and returns the
// name of the first.
func jsonCalls(s string, reg *tools.Registry) (string, bool) {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return "", false
	}
	var objs []map[string]any
	switch m := v.(type) {
	case map[string]any:
		objs = append(objs, m)
	case []any:
		for _, e := range m {
			o, ok := e.(map[string]any)
			if !ok {
				return "", false
			}
			objs = append(objs, o)
		}
	default:
		return "", false
	}
	if len(objs) == 0 {
		return "", false
	}
	first := ""
	for i, o := range objs {
		name, ok := jsonCallName(o, reg)
		if !ok {
			return "", false
		}
		if i == 0 {
			first = name
		}
	}
	return first, true
}

// jsonCallName reads the name of one JSON call object, unwrapping the
// {"function": {...}} form, and checks that it carries object arguments (or a
// string holding them) and names a tool the registry has or hides.
func jsonCallName(o map[string]any, reg *tools.Registry) (string, bool) {
	if f, ok := o["function"].(map[string]any); ok {
		o = f
	}
	name, _ := o["name"].(string)
	if name == "" {
		return "", false
	}
	args, ok := o["arguments"]
	if !ok {
		args, ok = o["parameters"]
	}
	if !ok || !isJSONObject(args) {
		return "", false
	}
	return knownTool(name, reg)
}

// isJSONObject reports whether v is a JSON object, or a string holding one.
func isJSONObject(v any) bool {
	if _, ok := v.(map[string]any); ok {
		return true
	}
	s, ok := v.(string)
	if !ok {
		return false
	}
	var m map[string]any
	return json.Unmarshal([]byte(s), &m) == nil
}

// knownTool reports whether reg has or hides name.
func knownTool(name string, reg *tools.Registry) (string, bool) {
	if _, ok := reg.Get(name); ok || reg.Hidden(name) {
		return name, true
	}
	return "", false
}
