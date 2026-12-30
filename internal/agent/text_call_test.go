package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextToolCall(t *testing.T) {
	a, _ := newAgent(t, "http://localhost")
	for name, c := range map[string]struct{ text, want string }{
		"bare JSON":               {`{"name":"read_file","arguments":{"path":"a.txt"}}`, "read_file"},
		"parameters":              {`{"name": "read_file", "parameters": {"path": "a.txt"}}`, "read_file"},
		"fenced":                  {"```json\n{\"name\":\"grep\",\"arguments\":{\"pattern\":\"x\"}}\n```", "grep"},
		"tagged":                  {"<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}\n</tool_call>", "list_dir"},
		"tag left open":           {"<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}", "list_dir"},
		"two tagged calls":        {"<tool_call>{\"name\":\"list_dir\",\"arguments\":{}}</tool_call>\n<tool_call>{\"name\":\"grep\",\"arguments\":{\"pattern\":\"x\"}}</tool_call>", "list_dir"},
		"a list":                  {`[{"name":"read_file","arguments":{"path":"a"}}]`, "read_file"},
		"function object":         {`{"type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}`, "read_file"},
		"XML style":               {"<tool_call>\n<function=read_file>\n<parameter=path>\na.txt\n</parameter>\n</function>\n</tool_call>", "read_file"},
		"XML style without a tag": {"<function=read_file>\n<parameter=path>a.txt</parameter>\n</function>", "read_file"},
		"after its thinking":      {"<think>\nI should read it.\n</think>\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"a\"}}", "read_file"},

		"an ordinary answer":         {"The file says hello.", ""},
		"empty":                      {"", ""},
		"a call inside an answer":    {"Use it like this:\n```json\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"a\"}}\n```\nThat reads a file.", ""},
		"JSON that is no call":       {`{"name":"Ada","age":36}`, ""},
		"a name that is no tool":     {`{"name":"launch","arguments":{}}`, ""},
		"a tool name, no arguments":  {`{"name":"read_file"}`, ""},
		"JSON with text behind it":   {`{"name":"read_file","arguments":{"path":"a"}} reads a file`, ""},
		"tags with an answer behind": {"<tool_call>{\"name\":\"list_dir\",\"arguments\":{}}</tool_call>\nThe folder is empty.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := textToolCall(c.text, a.Registry)
			if got != c.want || ok != (c.want != "") {
				t.Errorf("got %q, %v; want %q", got, ok, c.want)
			}
		})
	}
}

const writtenCall = "```json\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"a.txt\"}}\n```"

func TestAgentAsksForTheRealCall(t *testing.T) {
	srv, bodies := bodyCaptureServer(t, []string{
		finalResp(writtenCall),
		toolCallResp("c1", "read_file", `{"path":"a.txt"}`),
		finalResp("It says hello."),
	})
	defer srv.Close()
	a, ws := newAgent(t, srv.URL)
	if err := os.WriteFile(filepath.Join(ws.Root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	var decisions []string
	a.Audit = func(e AuditEntry) { decisions = append(decisions, e.Decision+" "+e.Tool) }
	out, err := a.Run(context.Background(), "read a.txt")
	if err != nil || out != "It says hello." {
		t.Fatalf("out %q, err %v", out, err)
	}
	if len(decisions) < 2 || decisions[0] != "text_call read_file" || decisions[1] != "executed read_file" {
		t.Errorf("audit: %v", decisions)
	}
	if second := bodies()[1]; !strings.Contains(second, "was not run") {
		t.Errorf("the model was not told that nothing ran: %s", second)
	}
}

func TestAgentFailsWhenCallsStayText(t *testing.T) {
	srv := scriptedServer(t, []string{finalResp(writtenCall), finalResp(writtenCall)})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	done := false
	a.Emit = func(e Event) { done = done || e.Kind == EventDone }
	_, err := a.Run(context.Background(), "read a.txt")
	var fe *FailureError
	if !errors.As(err, &fe) || fe.Code != FailureRetriesExhausted {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(fe.Msg, "read_file") || !strings.Contains(fe.Msg, "as text") {
		t.Errorf("message: %s", fe.Msg)
	}
	if done {
		t.Error("the run was reported as done")
	}
}

// A real call in between shows that the model can do it, so it is asked again.
func TestAgentAsksAgainAfterARealCall(t *testing.T) {
	srv := scriptedServer(t, []string{
		finalResp(writtenCall),
		toolCallResp("c1", "list_dir", `{}`),
		finalResp(writtenCall),
		finalResp("Done."),
	})
	defer srv.Close()
	a, _ := newAgent(t, srv.URL)
	if out, err := a.Run(context.Background(), "look around"); err != nil || out != "Done." {
		t.Fatalf("out %q, err %v", out, err)
	}
}
