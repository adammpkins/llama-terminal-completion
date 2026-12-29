package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// ---------- fakes and harness ----------

// fakeBackend is a controllable Backend for tests.
type fakeBackend struct {
	mu       sync.Mutex
	count    int
	newErr   error
	promptFn func(ctx context.Context, sessionID, text string, u Updater) (string, error)
}

func (f *fakeBackend) NewSession(_ context.Context, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.newErr != nil {
		return "", f.newErr
	}
	f.count++
	return fmt.Sprintf("sess-%d", f.count), nil
}

func (f *fakeBackend) Prompt(ctx context.Context, sessionID, text string, u Updater) (string, error) {
	if f.promptFn != nil {
		return f.promptFn(ctx, sessionID, text, u)
	}
	return "end_turn", nil
}

// pipeClient drives one Server over io.Pipe pairs. Messages the server
// sends are decoded and queued on ch; the test reads them with recv.
type pipeClient struct {
	t    *testing.T
	pw   *io.PipeWriter
	ch   chan map[string]any
	done chan error
}

// newPipeClient starts s.Serve over pipes and returns a client for it.
func newPipeClient(t *testing.T, s *Server) *pipeClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &pipeClient{t: t, pw: inW, ch: make(chan map[string]any, 1024), done: make(chan error, 1)}
	go func() {
		c.done <- s.Serve(context.Background(), inR, outW)
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("output line is not a JSON object: %v", err)
				continue
			}
			c.ch <- m
		}
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
	})
	return c
}

// write sends one JSON-RPC message to the server.
func (c *pipeClient) write(t *testing.T, msg any) {
	t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	if _, err := c.pw.Write(append(b, '\n')); err != nil {
		t.Fatalf("write to server: %v", err)
	}
}

// writeRaw sends one raw line to the server (for malformed-JSON tests).
func (c *pipeClient) writeRaw(t *testing.T, line string) {
	t.Helper()
	if _, err := c.pw.Write([]byte(line + "\n")); err != nil {
		t.Fatalf("write to server: %v", err)
	}
}

// recv waits for the next message from the server.
func (c *pipeClient) recv(t *testing.T) map[string]any {
	t.Helper()
	select {
	case m := <-c.ch:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a server message")
		return nil
	}
}

// waitServe waits for Serve to return and reports its error.
func (c *pipeClient) waitServe(t *testing.T) error {
	t.Helper()
	select {
	case err := <-c.done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Serve to return")
		return nil
	}
}

// closeInput ends the server's input stream.
func (c *pipeClient) closeInput(t *testing.T) {
	t.Helper()
	if err := c.pw.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}
}

// assertMsg compares a decoded message against the expected decoded message.
func assertMsg(t *testing.T, got, want map[string]any) {
	t.Helper()
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("message mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}

// wantError builds the expected error response for id and code.
func wantError(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": float64(code), "message": message},
	}
}

// updateMsg builds an expected session/update notification.
func updateMsg(sessionID string, update map[string]any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params":  map[string]any{"sessionId": sessionID, "update": update},
	}
}

// initAndNewSession performs initialize and session/new; the session id is
// sess-1.
func initAndNewSession(t *testing.T, c *pipeClient) {
	t.Helper()
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	if m := c.recv(t); m["id"] != "init" {
		t.Fatalf("unexpected initialize response: %v", m)
	}
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "new", "method": "session/new", "params": map[string]any{"cwd": t.TempDir()}})
	if m := c.recv(t); m["id"] != "new" {
		t.Fatalf("unexpected session/new response: %v", m)
	}
}

// waitClosed fails the test if ch is not closed in time.
func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the prompt to start")
	}
}

// waitOne fails the test if ch receives no value in time.
func waitOne(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a prompt to start")
	}
}

// ---------- tests ----------

func TestHappyPath(t *testing.T) {
	fake := &fakeBackend{}
	fake.promptFn = func(_ context.Context, sessionID, text string, u Updater) (string, error) {
		if sessionID != "sess-1" {
			t.Errorf("prompt session = %q, want sess-1", sessionID)
		}
		want := "hello\n\nFile file:///x.py:\nprint(1)\n\nFile: file:///doc.pdf\n\nworld"
		if text != want {
			t.Errorf("prompt text = %q, want %q", text, want)
		}
		u.Message("Hi there.")
		u.ToolStart("call-1", "Reading file", "read", []string{"/tmp/a.txt"}, json.RawMessage(`{"path":"/tmp/a.txt"}`))
		u.ToolEnd("call-1", true, "42 bytes")
		u.Message("Done.")
		return "end_turn", nil
	}
	s := &Server{Name: "lt", Version: "9.9.9", Backend: fake}
	c := newPipeClient(t, s)

	c.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      "init-1",
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion":    1,
			"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": true}},
			"clientInfo":         map[string]any{"name": "zed", "version": "1.0"},
		},
	})
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      "init-1",
		"result": map[string]any{
			"protocolVersion": float64(1),
			"agentCapabilities": map[string]any{
				"loadSession": false,
				"promptCapabilities": map[string]any{
					"embeddedContext": true,
					"image":           false,
					"audio":           false,
				},
			},
			"agentInfo":   map[string]any{"name": "lt", "version": "9.9.9"},
			"authMethods": []any{},
		},
	})

	c.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "session/new",
		"params": map[string]any{
			"cwd":        t.TempDir(),
			"mcpServers": []any{map[string]any{"name": "fs", "command": "/bin/fs-mcp", "args": []any{}, "env": []any{}}},
		},
	})
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(7),
		"result":  map[string]any{"sessionId": "sess-1"},
	})

	c.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      "prompt-1",
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": "sess-1",
			"prompt": []any{
				map[string]any{"type": "text", "text": "hello"},
				map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///x.py", "text": "print(1)"}},
				map[string]any{"type": "resource_link", "uri": "file:///doc.pdf", "name": "doc.pdf"},
				map[string]any{"type": "text", "text": "world"},
			},
		},
	})
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Hi there."},
	}))
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "call-1",
		"title":         "Reading file",
		"kind":          "read",
		"status":        "in_progress",
		"locations":     []any{map[string]any{"path": "/tmp/a.txt"}},
		"rawInput":      map[string]any{"path": "/tmp/a.txt"},
	}))
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call-1",
		"status":        "completed",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "42 bytes"}}},
	}))
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Done."},
	}))
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      "prompt-1",
		"result":  map[string]any{"stopReason": "end_turn"},
	})
}

func TestErrorCodes(t *testing.T) {
	fake := &fakeBackend{}
	fake.promptFn = func(_ context.Context, _ string, _ string, _ Updater) (string, error) {
		return "", errors.New("model exploded")
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "i0", "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	if m := c.recv(t); m["id"] != "i0" {
		t.Fatalf("unexpected initialize response: %v", m)
	}
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "n0", "method": "session/new", "params": map[string]any{"cwd": t.TempDir()}})
	assertMsg(t, c.recv(t), map[string]any{"jsonrpc": "2.0", "id": "n0", "result": map[string]any{"sessionId": "sess-1"}})

	// -32700: bad JSON
	c.writeRaw(t, `{not json`)
	assertMsg(t, c.recv(t), wantError(nil, -32700, "parse error"))

	// -32600: valid JSON that is not an object
	c.writeRaw(t, `[1,2,3]`)
	assertMsg(t, c.recv(t), wantError(nil, -32600, "invalid request"))

	// -32600: object without method or id
	c.writeRaw(t, `{}`)
	assertMsg(t, c.recv(t), wantError(nil, -32600, "invalid request"))

	// -32601: unknown method on a request
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 42, "method": "foo/bar"})
	assertMsg(t, c.recv(t), wantError(float64(42), -32601, "method not found: foo/bar"))

	// Unknown notifications are ignored: the next message must be the
	// initialize response, not an error for the notification.
	c.write(t, map[string]any{"jsonrpc": "2.0", "method": "foo/bar"})
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "i1", "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	if m := c.recv(t); m["id"] != "i1" {
		t.Fatalf("expected initialize response after unknown notification, got %v", m)
	}

	// Responses with unknown ids are ignored the same way.
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 999, "result": map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}})
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "i2", "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	if m := c.recv(t); m["id"] != "i2" {
		t.Fatalf("expected initialize response after unknown-id response, got %v", m)
	}

	// -32602: relative cwd
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new", "params": map[string]any{"cwd": "relative/dir"}})
	assertMsg(t, c.recv(t), wantError(float64(1), -32602, "cwd must be an absolute path"))

	// -32602: missing params
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new"})
	assertMsg(t, c.recv(t), wantError(float64(2), -32602, "missing or invalid params"))

	// -32602: unknown session
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": "nope",
		"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(3), -32602, "unknown session"))

	// -32602: missing sessionId
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{
		"prompt": []any{map[string]any{"type": "text", "text": "hi"}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(4), -32602, "missing or invalid params"))

	// -32602: missing prompt
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "session/prompt", "params": map[string]any{"sessionId": "sess-1"}})
	assertMsg(t, c.recv(t), wantError(float64(5), -32602, "missing or invalid params"))

	// -32602: unsupported content type
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "image", "data": "aGVsbG8=", "mimeType": "image/png"}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(6), -32602, `unsupported prompt content type "image"`))

	// -32602: resource block without text
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///x", "blob": "aGVsbG8="}}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(8), -32602, "resource block has no text"))

	// -32603: backend prompt error
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(9), -32603, "model exploded"))
}

func TestNewSessionBackendError(t *testing.T) {
	fake := &fakeBackend{newErr: errors.New("disk on fire")}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 11, "method": "session/new", "params": map[string]any{"cwd": t.TempDir()}})
	assertMsg(t, c.recv(t), wantError(float64(11), -32603, "disk on fire"))
}

func TestCancelDuringPrompt(t *testing.T) {
	fake := &fakeBackend{}
	started := make(chan struct{})
	release := make(chan struct{})
	fake.promptFn = func(ctx context.Context, _ string, _ string, u Updater) (string, error) {
		close(started)
		u.Message("working")
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "end_turn", nil
		}
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 21, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
	}})
	waitClosed(t, started)
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "working"},
	}))

	c.write(t, map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": "sess-1"}})
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(21),
		"result":  map[string]any{"stopReason": "cancelled"},
	})
}

func TestCancelDuringPermission(t *testing.T) {
	fake := &fakeBackend{}
	type permOutcome struct {
		allowed bool
		err     error
	}
	permCh := make(chan permOutcome, 1)
	fake.promptFn = func(ctx context.Context, _ string, _ string, u Updater) (string, error) {
		allowed, err := u.Permission(ctx, "call-9", "Run command", "rm -rf /")
		permCh <- permOutcome{allowed: allowed, err: err}
		if err != nil {
			return "", err
		}
		return "end_turn", nil
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 21, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
	}})

	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(1),
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "sess-1",
			"toolCall": map[string]any{
				"toolCallId": "call-9",
				"title":      "Run command",
				"content":    []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "rm -rf /"}}},
			},
			"options": []any{
				map[string]any{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
				map[string]any{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		},
	})

	c.write(t, map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": "sess-1"}})
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(21),
		"result":  map[string]any{"stopReason": "cancelled"},
	})

	select {
	case po := <-permCh:
		if po.allowed {
			t.Error("permission allowed = true, want false")
		}
		if po.err == nil {
			t.Error("permission err = nil, want the context error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the permission result")
	}
}

func TestPermissionOutcomes(t *testing.T) {
	cases := []struct {
		name    string
		outcome map[string]any
		allowed bool
	}{
		{"allow", map[string]any{"outcome": "selected", "optionId": "allow-once"}, true},
		{"reject", map[string]any{"outcome": "selected", "optionId": "reject-once"}, false},
		{"cancelled", map[string]any{"outcome": "cancelled"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeBackend{}
			permCh := make(chan bool, 1)
			fake.promptFn = func(_ context.Context, _ string, _ string, u Updater) (string, error) {
				allowed, err := u.Permission(context.Background(), "call-1", "Tool", "")
				if err != nil {
					t.Errorf("permission error: %v", err)
				}
				permCh <- allowed
				return "end_turn", nil
			}
			s := &Server{Name: "lt", Version: "1", Backend: fake}
			c := newPipeClient(t, s)
			initAndNewSession(t, c)

			c.write(t, map[string]any{"jsonrpc": "2.0", "id": 21, "method": "session/prompt", "params": map[string]any{
				"sessionId": "sess-1",
				"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
			}})

			req := c.recv(t)
			if req["method"] != "session/request_permission" {
				t.Fatalf("expected a permission request, got %v", req)
			}
			permID, ok := req["id"].(float64)
			if !ok {
				t.Fatalf("permission request id is not a number: %v", req["id"])
			}
			c.write(t, map[string]any{"jsonrpc": "2.0", "id": permID, "result": map[string]any{"outcome": tc.outcome}})

			assertMsg(t, c.recv(t), map[string]any{
				"jsonrpc": "2.0",
				"id":      float64(21),
				"result":  map[string]any{"stopReason": "end_turn"},
			})
			select {
			case got := <-permCh:
				if got != tc.allowed {
					t.Errorf("allowed = %v, want %v", got, tc.allowed)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for the permission result")
			}
		})
	}
}

func TestTwoSessionsInParallel(t *testing.T) {
	fake := &fakeBackend{}
	var inFlight, maxInFlight int64
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	fake.promptFn = func(ctx context.Context, _ string, _ string, _ Updater) (string, error) {
		n := atomic.AddInt64(&inFlight, 1)
		for {
			m := atomic.LoadInt64(&maxInFlight)
			if n <= m || atomic.CompareAndSwapInt64(&maxInFlight, m, n) {
				break
			}
		}
		entered <- struct{}{}
		select {
		case <-ctx.Done():
			atomic.AddInt64(&inFlight, -1)
			return "", ctx.Err()
		case <-release:
		}
		atomic.AddInt64(&inFlight, -1)
		return "end_turn", nil
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": "new2", "method": "session/new", "params": map[string]any{"cwd": t.TempDir()}})
	if m := c.recv(t); m["id"] != "new2" {
		t.Fatalf("unexpected session/new response: %v", m)
	}

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 31, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "a"}},
	}})
	waitOne(t, entered)
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 32, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-2",
		"prompt":    []any{map[string]any{"type": "text", "text": "b"}},
	}})
	waitOne(t, entered)
	if got := atomic.LoadInt64(&maxInFlight); got != 2 {
		t.Fatalf("max concurrent prompts = %d, want 2", got)
	}
	close(release)

	got := map[any]string{}
	for i := 0; i < 2; i++ {
		m := c.recv(t)
		res, ok := m["result"].(map[string]any)
		if !ok {
			t.Fatalf("expected a prompt response, got %v", m)
		}
		stop, ok := res["stopReason"].(string)
		if !ok {
			t.Fatalf("missing stopReason in %v", m)
		}
		got[m["id"]] = stop
	}
	if got[float64(31)] != "end_turn" || got[float64(32)] != "end_turn" {
		t.Fatalf("prompt results = %v, want end_turn for both ids", got)
	}
}

func TestSecondPromptOnBusySession(t *testing.T) {
	fake := &fakeBackend{}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fake.promptFn = func(ctx context.Context, _ string, _ string, _ Updater) (string, error) {
		entered <- struct{}{}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
		}
		return "end_turn", nil
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 41, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "a"}},
	}})
	waitOne(t, entered)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 42, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "b"}},
	}})
	assertMsg(t, c.recv(t), wantError(float64(42), -32602, "a prompt is already running for this session"))

	close(release)
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(41),
		"result":  map[string]any{"stopReason": "end_turn"},
	})
}

func TestTwoMegabyteLine(t *testing.T) {
	fake := &fakeBackend{}
	textCh := make(chan string, 1)
	fake.promptFn = func(_ context.Context, _ string, text string, _ Updater) (string, error) {
		textCh <- text
		return "end_turn", nil
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)

	big := strings.Repeat("x", 2<<20)
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 51, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": big}},
	}})
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(51),
		"result":  map[string]any{"stopReason": "end_turn"},
	})

	select {
	case got := <-textCh:
		if got != big {
			t.Fatalf("backend received %d bytes differing from the sent text", len(got))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the prompt text")
	}
}

func TestEndOfInputWhilePromptRuns(t *testing.T) {
	fake := &fakeBackend{}
	started := make(chan struct{})
	fake.promptFn = func(ctx context.Context, _ string, _ string, u Updater) (string, error) {
		close(started)
		u.Message("working")
		<-ctx.Done()
		return "", ctx.Err()
	}
	s := &Server{Name: "lt", Version: "1", Backend: fake}
	c := newPipeClient(t, s)
	initAndNewSession(t, c)

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": 61, "method": "session/prompt", "params": map[string]any{
		"sessionId": "sess-1",
		"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
	}})
	waitClosed(t, started)
	assertMsg(t, c.recv(t), updateMsg("sess-1", map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "working"},
	}))

	c.closeInput(t)
	if err := c.waitServe(t); err != nil {
		t.Fatalf("Serve returned %v, want nil", err)
	}
	assertMsg(t, c.recv(t), map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(61),
		"result":  map[string]any{"stopReason": "cancelled"},
	})
}

// The answer to a prompt means the session is free again: a client that sends
// its next prompt at once must never hear that one is still running.
func TestNextPromptRightAfterTheAnswer(t *testing.T) {
	c := newPipeClient(t, &Server{Name: "lt", Version: "1", Backend: &fakeBackend{}})
	initAndNewSession(t, c)
	for i := 0; i < 500; i++ {
		c.write(t, map[string]any{"jsonrpc": "2.0", "id": i, "method": "session/prompt", "params": map[string]any{
			"sessionId": "sess-1",
			"prompt":    []any{map[string]any{"type": "text", "text": "hi"}},
		}})
		if m := c.recv(t); m["error"] != nil {
			t.Fatalf("prompt %d was refused: %v", i, m["error"])
		}
	}
}

func TestReadErrorIsReported(t *testing.T) {
	s := &Server{Name: "lt", Version: "1", Backend: &fakeBackend{}}
	boom := errors.New("boom")
	if err := s.Serve(context.Background(), iotest.ErrReader(boom), io.Discard); !errors.Is(err, boom) {
		t.Fatalf("Serve returned %v, want the read error", err)
	}
}

// stuckInput blocks in Read, and in Close too, as os.Stdin does on Windows.
type stuckInput struct{ release chan struct{} }

func (s stuckInput) Read([]byte) (int, error) { <-s.release; return 0, io.EOF }
func (s stuckInput) Close() error             { <-s.release; return nil }

func TestCancelReturnsWhileInputIsBlocked(t *testing.T) {
	in := stuckInput{release: make(chan struct{})}
	defer close(in.release)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	s := &Server{Name: "lt", Version: "1", Backend: &fakeBackend{}}
	go func() { done <- s.Serve(ctx, in, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the cancel")
	}
}
