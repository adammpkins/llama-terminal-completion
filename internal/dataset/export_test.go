package dataset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

const finalAnswer = "Final answer, long enough."

func msg(role, content string) client.ChatMessage {
	return client.ChatMessage{Role: role, Content: content}
}

func txtPart(s string) client.ContentPart {
	return client.ContentPart{Type: "text", Text: s}
}

func imgPart(url string) client.ContentPart {
	return client.ContentPart{Type: "image_url", ImageURL: &client.ImageURL{URL: url}}
}

func withParts(content string, parts ...client.ContentPart) client.ChatMessage {
	return client.ChatMessage{Role: "user", Content: content, Parts: parts}
}

func call(id, name, args string) client.ToolCall {
	return client.ToolCall{ID: id, Type: "function", Function: client.FunctionCall{Name: name, Arguments: args}}
}

func toolResult(id, name, content string) client.ChatMessage {
	return client.ChatMessage{Role: "tool", ToolCallID: id, Name: name, Content: content}
}

func run(t *testing.T, o Options, convs ...[]client.ChatMessage) (string, Report) {
	t.Helper()
	var buf bytes.Buffer
	rep, err := Export(&buf, convs, o)
	if err != nil {
		t.Fatalf("Export returned error: %v", err)
	}
	return buf.String(), rep
}

func lines(t *testing.T, out string) []string {
	t.Helper()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("output does not end with a newline: %q", out)
	}
	all := strings.Split(out, "\n")
	return all[:len(all)-1]
}

// marshalLine builds the expected JSON line for msgs with the same wire
// types Export writes; the fixtures it is used on contain no HTML
// characters, so the result matches encodeExample byte for byte.
func marshalLine(t *testing.T, msgs ...client.ChatMessage) string {
	t.Helper()
	b, err := json.Marshal(example{Messages: toWire(msgs)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b) + "\n"
}

func TestExportBasicMultiTurn(t *testing.T) {
	conv := []client.ChatMessage{
		msg("system", "You are helpful."),
		msg("user", "First question here?"),
		msg("assistant", "Answer one with enough length."),
		msg("user", "Second question here?"),
		msg("assistant", "Answer two with enough length."),
	}
	out, rep := run(t, Options{}, conv)
	got := lines(t, out)
	want := []string{
		`{"messages":[{"role":"system","content":"You are helpful."},{"role":"user","content":"First question here?"},{"role":"assistant","content":"Answer one with enough length."}]}`,
		`{"messages":[{"role":"system","content":"You are helpful."},{"role":"user","content":"First question here?"},{"role":"assistant","content":"Answer one with enough length."},{"role":"user","content":"Second question here?"},{"role":"assistant","content":"Answer two with enough length."}]}`,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\ngot  %s\nwant %s", i+1, got[i], want[i])
		}
	}
	wantRep := Report{Conversations: 1, Examples: 2}
	if rep != wantRep {
		t.Errorf("report = %+v, want %+v", rep, wantRep)
	}
}

func TestExportLeavesBrokenTurnsOutOfTheHistory(t *testing.T) {
	dangling := client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "grep", "{}")}}
	for name, broken := range map[string][]client.ChatMessage{
		"no answer after a tool": {msg("user", "q1"), dangling, toolResult("c1", "grep", "x")},
		"no answer at all":       {msg("user", "q1")},
		"a call without result":  {msg("user", "q1"), dangling},
	} {
		conv := append(broken[:len(broken):len(broken)], msg("user", "q2"), msg("assistant", finalAnswer))
		out, rep := run(t, Options{KeepTools: true}, conv)
		want := `{"messages":[{"role":"user","content":"q2"},{"role":"assistant","content":"` + finalAnswer + `"}]}` + "\n"
		if out != want || rep != (Report{Conversations: 1, Examples: 1}) {
			t.Errorf("%s: got %q, %+v", name, out, rep)
		}
	}
}

func TestExportWithoutToolsHasNoEmptyMessages(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q"),
		{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "grep", "{}")}},
		toolResult("c1", "grep", "x"),
		msg("assistant", finalAnswer),
	}
	out, _ := run(t, Options{}, conv)
	if want := `{"messages":[{"role":"user","content":"q"},{"role":"assistant","content":"` + finalAnswer + `"}]}` + "\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestExportDeclinedTurnExcludedFromHistory(t *testing.T) {
	conv := []client.ChatMessage{
		msg("system", "sys prompt"),
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "write_file", "{}")}},
		toolResult("c1", "write_file", "The user declined this call to write_file."),
		msg("user", "q2"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	got := lines(t, out)
	want := []string{
		`{"messages":[{"role":"system","content":"sys prompt"},{"role":"user","content":"q2"},{"role":"assistant","content":"` + finalAnswer + `"}]}`,
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %d lines %q, want 1 line %q", len(got), got, want[0])
	}
	wantRep := Report{Conversations: 1, Examples: 1, SkippedDeclined: 1}
	if rep != wantRep {
		t.Errorf("report = %+v, want %+v", rep, wantRep)
	}
}

func TestExportBlockedTurnSkipped(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "run_command", "{}")}},
		toolResult("c1", "run_command", "This call was blocked by a rule: rm -rf /"),
		msg("user", "q2"),
		msg("assistant", finalAnswer),
	}
	_, rep := run(t, Options{}, conv)
	if rep.SkippedDeclined != 1 || rep.Examples != 1 {
		t.Errorf("report = %+v, want SkippedDeclined 1 and Examples 1", rep)
	}
}

func TestExportDeclinedPhraseMidStringIsNotDeclined(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "grep", "{}")}},
		toolResult("c1", "grep", "note: The user declined this call earlier"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{KeepTools: true}, conv)
	if rep.SkippedDeclined != 0 || rep.Examples != 1 {
		t.Fatalf("report = %+v, want no skips and one example", rep)
	}
	if !strings.Contains(out, "note: The user declined this call earlier") {
		t.Errorf("tool result missing from output: %s", out)
	}
}

func TestExportDeclinedTurnThatEndsWellIsStillSkipped(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "write_file", "{}")}},
		toolResult("c1", "write_file", "The user declined this call."),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	if out != "" {
		t.Errorf("expected no output, got %q", out)
	}
	if rep.SkippedDeclined != 1 || rep.Examples != 0 {
		t.Errorf("report = %+v, want SkippedDeclined 1 and no examples", rep)
	}
}

func TestExportKeepToolsFalseFilters(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", Content: "Thinking out loud.", ToolCalls: []client.ToolCall{call("c1", "grep", `{"pattern":"x"}`)}},
		toolResult("c1", "grep", "found it"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	got := lines(t, out)
	want := []string{
		`{"messages":[{"role":"user","content":"q1"},{"role":"assistant","content":"Thinking out loud."},{"role":"assistant","content":"` + finalAnswer + `"}]}`,
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %d lines %q, want 1 line %q", len(got), got, want[0])
	}
	if strings.Contains(out, "tool_call") || strings.Contains(out, "found it") {
		t.Errorf("tool data leaked into output: %s", out)
	}
	if rep.Examples != 1 {
		t.Errorf("report = %+v, want one example", rep)
	}
}

func TestExportKeepToolsTrueKeeps(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", Content: "Thinking out loud.", ToolCalls: []client.ToolCall{call("c1", "grep", `{"pattern":"x"}`)}},
		toolResult("c1", "grep", "found it"),
		msg("assistant", finalAnswer),
	}
	out, _ := run(t, Options{KeepTools: true}, conv)
	got := lines(t, out)
	want := []string{
		`{"messages":[{"role":"user","content":"q1"},{"role":"assistant","content":"Thinking out loud.","tool_calls":[{"id":"c1","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]},{"role":"tool","content":"found it","tool_call_id":"c1","name":"grep"},{"role":"assistant","content":"` + finalAnswer + `"}]}`,
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %d lines %q, want 1 line %q", len(got), got, want[0])
	}
}

func TestExportDanglingToolCallSkippedShort(t *testing.T) {
	// The tool call in the current turn has no result.
	conv1 := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "grep", "{}")}},
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{KeepTools: true}, conv1)
	if out != "" || rep.SkippedShort != 1 || rep.Examples != 0 {
		t.Errorf("conv1: out %q, report %+v; want no output and SkippedShort 1", out, rep)
	}
}

func TestExportImageUserMessageKeepsTextOnly(t *testing.T) {
	conv := []client.ChatMessage{
		withParts("look at this", txtPart("look at this"), imgPart("data:image/png;base64,AAAA")),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	got := lines(t, out)
	want := []string{
		`{"messages":[{"role":"user","content":"look at this"},{"role":"assistant","content":"` + finalAnswer + `"}]}`,
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %d lines %q, want 1 line %q", len(got), got, want[0])
	}
	if strings.Contains(out, "image_url") || strings.Contains(out, "base64") {
		t.Errorf("image data leaked into output: %s", out)
	}
	if rep.Examples != 1 {
		t.Errorf("report = %+v, want one example", rep)
	}
}

func TestExportImageUserMessageJoinsTextParts(t *testing.T) {
	conv := []client.ChatMessage{
		withParts("a\nb", txtPart("a"), imgPart("data:image/png;base64,AAAA"), txtPart("b")),
		msg("assistant", finalAnswer),
	}
	out, _ := run(t, Options{}, conv)
	if !strings.Contains(out, `"content":"a\nb"`) {
		t.Errorf("text parts not joined: %s", out)
	}
}

func TestExportImageOnlyUserMessageHasEmptyContent(t *testing.T) {
	conv := []client.ChatMessage{
		withParts("", imgPart("data:image/png;base64,AAAA")),
		msg("assistant", finalAnswer),
	}
	out, _ := run(t, Options{}, conv)
	got := lines(t, out)
	if len(got) != 1 || !strings.HasPrefix(got[0], `{"messages":[{"role":"user","content":""},`) {
		t.Errorf("got %q, want empty user content", got)
	}
}

func TestExportShortFinalAnswer(t *testing.T) {
	short19 := strings.Repeat("a", 19)
	conv := []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", short19),
	}
	out, rep := run(t, Options{}, conv)
	if out != "" || rep.SkippedShort != 1 {
		t.Errorf("19 chars: out %q, report %+v; want skipped as short", out, rep)
	}

	exact20 := strings.Repeat("a", 20)
	conv = []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", exact20),
	}
	out, rep = run(t, Options{}, conv)
	if rep.Examples != 1 || rep.SkippedShort != 0 {
		t.Errorf("20 chars: out %q, report %+v; want exported", out, rep)
	}

	// Character count is in runes, not bytes: 19 multibyte runes are short.
	rune19 := strings.Repeat("\u00e9", 19)
	conv = []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", rune19),
	}
	out, rep = run(t, Options{}, conv)
	if out != "" || rep.SkippedShort != 1 {
		t.Errorf("19 runes: out %q, report %+v; want skipped as short", out, rep)
	}
}

func TestExportMaxBytesDropsOldestTurns(t *testing.T) {
	sys := msg("system", "S")
	u1 := msg("user", "Q"+strings.Repeat("q", 98))
	a1 := msg("assistant", "A"+strings.Repeat("a", 98))
	u2 := msg("user", "Q2"+strings.Repeat("q", 97))
	a2 := msg("assistant", "A2"+strings.Repeat("a", 97))
	u3 := msg("user", "Q3"+strings.Repeat("q", 97))
	a3 := msg("assistant", "A3"+strings.Repeat("a", 97))
	conv := []client.ChatMessage{sys, u1, a1, u2, a2, u3, a3}

	full := marshalLine(t, sys, u1, a1, u2, a2, u3, a3)
	full2 := marshalLine(t, sys, u1, a1, u2, a2)
	reduced := marshalLine(t, sys, u2, a2, u3, a3)

	// The third example is one byte too large, so its oldest earlier turn is
	// dropped; turns one and two fit as-is.
	out, rep := run(t, Options{MaxBytes: len(full) - 1}, conv)
	want := []string{strings.TrimSuffix(marshalLine(t, sys, u1, a1), "\n"), strings.TrimSuffix(full2, "\n"), strings.TrimSuffix(reduced, "\n")}
	checkLines(t, out, want)
	if rep.Examples != 3 {
		t.Errorf("one drop: report = %+v, want three examples", rep)
	}

	// Now even two turns do not fit: each example keeps only the system
	// message and its own turn.
	out, rep = run(t, Options{MaxBytes: len(reduced) - 1}, conv)
	want = []string{
		strings.TrimSuffix(marshalLine(t, sys, u1, a1), "\n"),
		strings.TrimSuffix(marshalLine(t, sys, u2, a2), "\n"),
		strings.TrimSuffix(marshalLine(t, sys, u3, a3), "\n"),
	}
	checkLines(t, out, want)
	if rep.Examples != 3 {
		t.Errorf("two drops: report = %+v, want three examples", rep)
	}
}

// checkLines asserts that out holds exactly the given lines.
func checkLines(t *testing.T, out string, want []string) {
	t.Helper()
	got := lines(t, out)
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\ngot  %s\nwant %s", i+1, got[i], want[i])
		}
	}
}

func TestExportSkippedLarge(t *testing.T) {
	big := strings.Repeat("x", 1000)
	conv := []client.ChatMessage{
		msg("user", big),
		msg("assistant", big),
	}
	alone := marshalLine(t, msg("user", big), msg("assistant", big))
	out, rep := run(t, Options{MaxBytes: len(alone) - 1}, conv)
	if out != "" {
		t.Errorf("expected no output, got %d bytes", len(out))
	}
	if rep.SkippedLarge != 1 || rep.Examples != 0 {
		t.Errorf("report = %+v, want SkippedLarge 1", rep)
	}
}

func TestExportDefaultMaxBytesIs64KiB(t *testing.T) {
	// Each turn is about 50 KiB, so at most one earlier turn fits next to
	// the current one under the 64 KiB default.
	sys := msg("system", "S")
	mkU := func(tag string) client.ChatMessage { return msg("user", tag+strings.Repeat("q", 24999)) }
	mkA := func(tag string) client.ChatMessage { return msg("assistant", tag+strings.Repeat("a", 24999)) }
	conv := []client.ChatMessage{sys, mkU("Q1"), mkA("A1"), mkU("Q2"), mkA("A2"), mkU("Q3"), mkA("A3")}

	out, rep := run(t, Options{}, conv) // MaxBytes 0 = 64 KiB
	want := []string{
		strings.TrimSuffix(marshalLine(t, sys, mkU("Q1"), mkA("A1")), "\n"),
		strings.TrimSuffix(marshalLine(t, sys, mkU("Q2"), mkA("A2")), "\n"),
		strings.TrimSuffix(marshalLine(t, sys, mkU("Q3"), mkA("A3")), "\n"),
	}
	checkLines(t, out, want)
	if rep.Examples != 3 {
		t.Errorf("report = %+v, want three examples", rep)
	}
}

func TestExportDuplicatesWrittenOnce(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "same question"),
		msg("assistant", "Same answer, long enough."),
	}
	out, rep := run(t, Options{}, conv, conv)
	got := lines(t, out)
	if len(got) != 1 {
		t.Fatalf("got %d lines, want 1: %q", len(got), got)
	}
	if rep.Examples != 1 || rep.Duplicates != 1 || rep.Conversations != 2 {
		t.Errorf("report = %+v, want Examples 1, Duplicates 1, Conversations 2", rep)
	}

	// A different system prompt makes the examples different.
	convA := append([]client.ChatMessage{msg("system", "A")}, conv...)
	convB := append([]client.ChatMessage{msg("system", "B")}, conv...)
	out, rep = run(t, Options{}, convA, convB)
	if len(lines(t, out)) != 2 || rep.Duplicates != 0 {
		t.Errorf("different systems: %d lines, report %+v; want 2 lines, no duplicates", len(out), rep)
	}
}

func TestExportRedactsSecretsInContent(t *testing.T) {
	cases := []struct {
		name   string
		answer string
		want   string
		n      int
	}{
		{"openai key", "key sk-01234567890123456789 end", "key [redacted] end", 1},
		{"github token", "ghp_01234789012345678901234567890123", "[redacted]", 1},
		{"aws key", "AKIAIOSFODNN7EXAMPLE", "[redacted]", 1},
		{"bearer", "Authorization: Bearer 01234567890123456789", "Authorization: [redacted]", 1},
		{"password", "please set password=hunter2 now", "please set password=[redacted] now", 1},
		{"pem block", "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----", "[redacted]", 1},
		{"clean", "nothing to see here at all", "nothing to see here at all", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conv := []client.ChatMessage{
				msg("user", "please look"),
				msg("assistant", tc.answer),
			}
			out, rep := run(t, Options{}, conv)
			wantLine := marshalLine(t, msg("user", "please look"), msg("assistant", tc.want))
			if out != wantLine {
				t.Errorf("got %q, want %q", out, wantLine)
			}
			if rep.Redactions != tc.n || rep.Examples != 1 {
				t.Errorf("report = %+v, want Redactions %d", rep, tc.n)
			}
		})
	}
}

func TestExportRedactsToolArguments(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "run_command", `{"cmd":"echo sk-01234567890123456789"}`)}},
		toolResult("c1", "run_command", "done"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{KeepTools: true}, conv)
	want := `{"messages":[{"role":"user","content":"q1"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"run_command","arguments":"{\"cmd\":\"echo [redacted]\"}"}}]},{"role":"tool","content":"done","tool_call_id":"c1","name":"run_command"},{"role":"assistant","content":"` + finalAnswer + `"}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if rep.Redactions != 1 {
		t.Errorf("report = %+v, want Redactions 1", rep)
	}

	// The redacted arguments must still be valid JSON.
	var parsed struct {
		Messages []client.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if got := parsed.Messages[1].ToolCalls[0].Function.Arguments; got != `{"cmd":"echo [redacted]"}` {
		t.Errorf("arguments = %q, want %q", got, `{"cmd":"echo [redacted]"}`)
	}
}

func TestExportRedactsNestedAndMalformedToolArguments(t *testing.T) {
	nested := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "http", `{"headers":{"Authorization":"Bearer 01234567890123456789"},"n":3}`)}},
		toolResult("c1", "http", "ok"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{KeepTools: true}, nested)
	var parsed struct {
		Messages []client.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if got := parsed.Messages[1].ToolCalls[0].Function.Arguments; got != `{"headers":{"Authorization":"[redacted]"},"n":3}` {
		t.Errorf("nested arguments = %q, want %q", got, `{"headers":{"Authorization":"[redacted]"},"n":3}`)
	}
	if rep.Redactions != 1 {
		t.Errorf("report = %+v, want Redactions 1", rep)
	}

	malformed := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "http", "not json sk-01234567890123456789")}},
		toolResult("c1", "http", "ok"),
		msg("assistant", finalAnswer),
	}
	out, rep = run(t, Options{KeepTools: true}, malformed)
	if !strings.Contains(out, "not json [redacted]") {
		t.Errorf("malformed arguments not redacted: %s", out)
	}
	if rep.Redactions != 1 {
		t.Errorf("report = %+v, want Redactions 1", rep)
	}
}

func TestExportRedactsToolResultContent(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "run_command", "{}")}},
		toolResult("c1", "run_command", "password=hunter2"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{KeepTools: true}, conv)
	if !strings.Contains(out, `"content":"password=[redacted]"`) {
		t.Errorf("tool result not redacted: %s", out)
	}
	if rep.Redactions != 1 {
		t.Errorf("report = %+v, want Redactions 1", rep)
	}
}

func TestExportRedactionsCountedOnlyForWrittenExamples(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		client.ChatMessage{Role: "assistant", ToolCalls: []client.ToolCall{call("c1", "write_file", `{"path":"/tmp/x"}`)}},
		toolResult("c1", "write_file", "The user declined this call. token: abc123"),
		msg("user", "q2"),
		msg("assistant", "Final answer with sk-01234567890123456789 inside."),
	}
	out, rep := run(t, Options{}, conv)
	want := `{"messages":[{"role":"user","content":"q2"},{"role":"assistant","content":"Final answer with [redacted] inside."}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	wantRep := Report{Conversations: 1, Examples: 1, SkippedDeclined: 1, Redactions: 1}
	if rep != wantRep {
		t.Errorf("report = %+v, want %+v", rep, wantRep)
	}
}

func TestExportStripAppliedToUserMessages(t *testing.T) {
	strip := func(s string) string { return strings.ReplaceAll(s, "NOISE", "") }
	conv := []client.ChatMessage{
		msg("user", "please NOISE do this"),
		msg("assistant", "NOISE "+finalAnswer),
	}
	out, _ := run(t, Options{Strip: strip}, conv)
	want := `{"messages":[{"role":"user","content":"please  do this"},{"role":"assistant","content":"NOISE ` + finalAnswer + `"}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}

	// Strip applies to user messages in the history of later turns too.
	conv2 := []client.ChatMessage{
		msg("user", "first NOISE q"),
		msg("assistant", finalAnswer),
		msg("user", "second NOISE q"),
		msg("assistant", finalAnswer),
	}
	out, _ = run(t, Options{Strip: strip}, conv2)
	lines := lines(t, out)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	if !strings.Contains(lines[1], `"content":"first  q"`) || !strings.Contains(lines[1], `"content":"second  q"`) {
		t.Errorf("history user messages not stripped: %s", lines[1])
	}
}

func TestExportNoHTMLEscaping(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "what is <b>&</b> ?"),
		msg("assistant", "Use <div> & \"quotes\" here."),
	}
	out, _ := run(t, Options{}, conv)
	want := `{"messages":[{"role":"user","content":"what is <b>&</b> ?"},{"role":"assistant","content":"Use <div> & \"quotes\" here."}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if strings.Contains(out, `\u003c`) || strings.Contains(out, `\u003e`) || strings.Contains(out, `\u0026`) {
		t.Errorf("HTML characters were escaped: %s", out)
	}
}

func TestExportEveryLineEndsWithNewline(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", "Answer one with enough length."),
		msg("user", "q2"),
		msg("assistant", "Answer two with enough length."),
	}
	out, _ := run(t, Options{}, conv)
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("output does not end with a newline")
	}
	parts := strings.Split(out, "\n")
	if len(parts) != 3 || parts[2] != "" {
		t.Fatalf("expected 2 lines plus trailing empty part, got %d parts", len(parts))
	}
	for i, p := range parts[:2] {
		if p == "" {
			t.Errorf("line %d is empty", i+1)
		}
	}
}

func snapshot(conv []client.ChatMessage) string {
	var b strings.Builder
	for _, m := range conv {
		fmt.Fprintf(&b, "%s|%s|", m.Role, m.Content)
		for _, p := range m.Parts {
			url := ""
			if p.ImageURL != nil {
				url = p.ImageURL.URL
			}
			fmt.Fprintf(&b, "[%s:%s:%s]", p.Type, p.Text, url)
		}
		for _, tc := range m.ToolCalls {
			fmt.Fprintf(&b, "(%s:%s:%s)", tc.ID, tc.Function.Name, tc.Function.Arguments)
		}
		fmt.Fprintf(&b, "|%s|%s;\n", m.ToolCallID, m.Name)
	}
	return b.String()
}

func TestExportInputNotModified(t *testing.T) {
	conv := []client.ChatMessage{
		msg("system", "sys sk-01234567890123456789"),
		withParts("hello sk-01234567890123456789", txtPart("hello sk-01234567890123456789"), imgPart("data:image/png;base64,AAAA")),
		client.ChatMessage{Role: "assistant", Content: "answer sk-01234567890123456789", ToolCalls: []client.ToolCall{call("c1", "t", `{"k":"sk-01234567890123456789"}`)}},
		toolResult("c1", "t", "res sk-01234567890123456789"),
		msg("assistant", finalAnswer),
	}
	before := snapshot(conv)
	run(t, Options{KeepTools: true, Strip: strings.ToUpper}, conv)
	if after := snapshot(conv); after != before {
		t.Errorf("input modified:\nbefore %safter  %s", before, after)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

func TestExportWriteError(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", finalAnswer),
	}
	rep, err := Export(failWriter{}, [][]client.ChatMessage{conv}, Options{})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v, want boom", err)
	}
	if rep.Examples != 0 {
		t.Errorf("report = %+v, want no written examples", rep)
	}
}

func TestExportLeadingAssistantIncluded(t *testing.T) {
	conv := []client.ChatMessage{
		msg("assistant", "Hello! How can I help you today?"),
		msg("user", "q1"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	want := `{"messages":[{"role":"assistant","content":"Hello! How can I help you today?"},{"role":"user","content":"q1"},{"role":"assistant","content":"` + finalAnswer + `"}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if rep.Examples != 1 {
		t.Errorf("report = %+v, want one example", rep)
	}
}

func TestExportShortEarlierTurnStaysInHistory(t *testing.T) {
	conv := []client.ChatMessage{
		msg("user", "q1"),
		msg("assistant", "ok"),
		msg("user", "q2"),
		msg("assistant", finalAnswer),
	}
	out, rep := run(t, Options{}, conv)
	want := `{"messages":[{"role":"user","content":"q1"},{"role":"assistant","content":"ok"},{"role":"user","content":"q2"},{"role":"assistant","content":"` + finalAnswer + `"}]}` + "\n"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	wantRep := Report{Conversations: 1, Examples: 1, SkippedShort: 1}
	if rep != wantRep {
		t.Errorf("report = %+v, want %+v", rep, wantRep)
	}
}

func TestExportEmptyInputs(t *testing.T) {
	out, rep := run(t, Options{})
	if out != "" || rep != (Report{}) {
		t.Errorf("no conversations: out %q, report %+v", out, rep)
	}
	out, rep = run(t, Options{}, []client.ChatMessage{}, []client.ChatMessage{msg("system", "only a system message")})
	if out != "" || rep != (Report{Conversations: 2}) {
		t.Errorf("empty conversations: out %q, report %+v", out, rep)
	}
}
