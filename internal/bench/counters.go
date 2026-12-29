package bench

import (
	"encoding/json"
	"strings"
)

// Counters counts what scenario runs did, so a change can be measured before
// and after. It is comparable with ==.
type Counters struct {
	ToolCalls   int
	FailedCalls int
	EditMisses  int
	TextCalls   int
	DurationMs  int64
}

// Add returns c plus o.
func (c Counters) Add(o Counters) Counters {
	c.ToolCalls += o.ToolCalls
	c.FailedCalls += o.FailedCalls
	c.EditMisses += o.EditMisses
	c.TextCalls += o.TextCalls
	c.DurationMs += o.DurationMs
	return c
}

// CountRun derives the counters from a run's audit rows and its final answer.
func CountRun(r *RunResult) Counters {
	var c Counters
	for _, a := range r.Audit {
		if a.Tool == "task_metrics" {
			c.DurationMs += a.DurationMs // metrics rows measure; they are not calls
			continue
		}
		if a.Decision == "text_call" {
			c.TextCalls++ // a call the model wrote as text instead of calling
			continue
		}
		c.ToolCalls++
		if a.Decision == "error" || a.Decision == "unknown_tool" {
			c.FailedCalls++
		}
		if a.Tool == "edit_file" && a.Decision == "error" &&
			(strings.Contains(a.Error, "not found") || strings.Contains(a.Error, "matches")) {
			c.EditMisses++
		}
	}
	if looksLikeTextCall(r.Final) {
		c.TextCalls++
	}
	return c
}

// looksLikeTextCall reports whether a final answer is itself a tool call the
// model wrote as text: after dropping a code fence around everything, it
// starts with a tool-call marker, or it is a JSON object naming a tool with
// an arguments or parameters key.
func looksLikeTextCall(final string) bool {
	s := strings.TrimSpace(final)
	if len(s) >= 6 && strings.HasPrefix(s, "```") && strings.HasSuffix(s, "```") {
		body := s[3:]
		if i := strings.IndexByte(body, '\n'); i >= 0 {
			body = body[i+1:]
		}
		s = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	if strings.HasPrefix(s, "<tool_call>") || strings.HasPrefix(s, "<function=") {
		return true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		return false
	}
	name, ok := obj["name"]
	if !ok {
		return false
	}
	var n string
	if err := json.Unmarshal(name, &n); err != nil {
		return false
	}
	_, hasArgs := obj["arguments"]
	_, hasParams := obj["parameters"]
	return hasArgs || hasParams
}
