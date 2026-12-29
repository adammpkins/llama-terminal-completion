// Package acp implements the agent side of Agent Client Protocol version 1:
// newline-delimited JSON-RPC on standard input and output, so editors such as
// Zed, JetBrains and Neovim can launch `lt acp`. It serves one client
// connection per Serve call and delegates all agent work to a Backend; the
// package contains only the protocol and never imports lt's agent.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// JSON-RPC 2.0 error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// maxLineBytes is the largest message line Serve accepts (32 MiB).
const maxLineBytes = 32 << 20

// Backend performs the agent work behind the protocol.
type Backend interface {
	// NewSession creates a conversation rooted at cwd and returns its ID.
	NewSession(ctx context.Context, cwd string) (id string, err error)
	// Prompt runs one turn of the conversation; u reports progress and asks
	// for permission. ctx is cancelled by session/cancel.
	Prompt(ctx context.Context, sessionID, text string, u Updater) (stopReason string, err error)
}

// Updater receives progress from a running prompt. Its methods are called
// from the turn's goroutine and translate into session/update notifications
// and session/request_permission requests toward the client.
type Updater interface {
	// Message streams one chunk of the agent reply (agent_message_chunk).
	Message(text string)
	// ToolStart announces a tool call that is now running (tool_call with
	// status in_progress); paths become locations and rawInput is forwarded
	// verbatim when non-empty.
	ToolStart(id, title, kind string, paths []string, rawInput json.RawMessage)
	// ToolEnd finishes a tool call (tool_call_update, completed or failed);
	// text is reported as content when non-empty.
	ToolEnd(id string, ok bool, text string)
	// Permission asks the client to approve a tool call
	// (session/request_permission) and reports whether it was allowed. It
	// returns (false, ctx.Err()) once ctx is cancelled.
	Permission(ctx context.Context, id, title, detail string) (allowed bool, err error)
}

// Server serves the ACP protocol to one connected client. Name and Version
// are advertised in the initialize response; Backend performs the work and
// must be set before calling Serve. One Serve call handles one connection.
type Server struct {
	// Name is advertised as agentInfo.name in the initialize response.
	Name string
	// Version is advertised as agentInfo.version in the initialize response.
	Version string
	// Backend performs the agent work for this server.
	Backend Backend

	ctx        context.Context
	w          *lineWriter
	mu         sync.Mutex
	sessions   map[string]*session
	pending    map[int]*pendingPermission
	nextPermID int64
	turns      sync.WaitGroup
	closeInput sync.Once
	readErr    error // why reading stopped; set before the lines channel closes
}

// Serve reads JSON-RPC messages from in, one per line, and writes responses
// and notifications to out. It returns nil when in reaches end of input or
// ctx is cancelled, and the error when reading fails or a line is too long.
// In every case each running turn is cancelled and waited for, and every
// pending permission ends, before returning.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if s.Backend == nil {
		return errors.New("acp: backend is required")
	}
	s.ctx = ctx
	s.w = &lineWriter{w: bufio.NewWriter(out)}
	s.sessions = make(map[string]*session)
	s.pending = make(map[int]*pendingPermission)

	lines := make(chan []byte, 64)
	go s.readLoop(ctx, in, lines)
	for {
		select {
		case <-ctx.Done():
			s.shutdown(in)
			return nil
		case line, ok := <-lines:
			if !ok {
				s.shutdown(in)
				if s.readErr != nil && ctx.Err() == nil {
					return fmt.Errorf("acp: read input: %w", s.readErr)
				}
				return nil
			}
			s.handleLine(line)
		}
	}
}

// readLoop scans in line by line and forwards each line to lines until the
// input ends or ctx is cancelled. It never interprets messages.
func (s *Server) readLoop(ctx context.Context, in io.Reader, lines chan<- []byte) {
	defer close(lines)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		select {
		case lines <- line:
		case <-ctx.Done():
			return
		}
	}
	s.readErr = sc.Err()
}

// shutdown closes the input (unblocking the reader), cancels every running
// turn, and waits for the turns to finish.
func (s *Server) shutdown(in io.Reader) {
	s.closeInput.Do(func() {
		if c, ok := in.(io.Closer); ok {
			// Closing standard input on Windows waits for the read in
			// progress, so it must not hold up the shutdown.
			go func() { _ = c.Close() }()
		}
	})
	s.mu.Lock()
	for _, sess := range s.sessions {
		sess.mu.Lock()
		if sess.cancel != nil {
			sess.cancel()
		}
		sess.mu.Unlock()
	}
	s.mu.Unlock()
	s.turns.Wait()
}

// handleLine decodes one message line and dispatches it as a request, a
// notification, or a response to one of our permission requests.
func (s *Server) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var probe json.RawMessage
	if err := json.Unmarshal(line, &probe); err != nil {
		s.replyError(nil, codeParseError, "parse error")
		return
	}
	if len(probe) == 0 || probe[0] != '{' {
		s.replyError(nil, codeInvalidRequest, "invalid request")
		return
	}
	var env struct {
		ID     *json.RawMessage `json:"id"`
		Method *json.RawMessage `json:"method"`
		Params json.RawMessage  `json:"params"`
	}
	if err := json.Unmarshal(probe, &env); err != nil {
		s.replyError(nil, codeInvalidRequest, "invalid request")
		return
	}
	if env.Method != nil {
		var method string
		if err := json.Unmarshal(*env.Method, &method); err != nil {
			s.replyError(env.ID, codeInvalidRequest, "invalid request")
			return
		}
		s.dispatch(method, env.ID, env.Params)
		return
	}
	if env.ID != nil {
		s.routeResponse(probe, *env.ID)
		return
	}
	s.replyError(nil, codeInvalidRequest, "invalid request")
}

// dispatch routes a request or notification by method name. Unknown methods
// answer -32601 when they carry an id; unknown notifications are ignored.
func (s *Server) dispatch(method string, id *json.RawMessage, params json.RawMessage) {
	switch method {
	case "initialize":
		s.handleInitialize(id)
	case "session/new":
		s.handleNewSession(id, params)
	case "session/prompt":
		s.handlePrompt(id, params)
	case "session/cancel":
		s.handleCancel(params)
	default:
		if id != nil {
			s.replyError(id, codeMethodNotFound, fmt.Sprintf("method not found: %s", method))
		}
	}
}

// handleInitialize answers the handshake: protocol version 1 always, no auth
// methods, no session loading, and prompt capabilities for embedded context
// only (no image or audio).
func (s *Server) handleInitialize(id *json.RawMessage) {
	s.reply(id, map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{
			"loadSession": false,
			"promptCapabilities": map[string]any{
				"embeddedContext": true,
				"image":           false,
				"audio":           false,
			},
		},
		"agentInfo": map[string]any{
			"name":    s.Name,
			"version": s.Version,
		},
		"authMethods": []any{},
	})
}

// handleNewSession creates a session. cwd must be an absolute path;
// mcpServers are accepted and ignored.
func (s *Server) handleNewSession(id *json.RawMessage, params json.RawMessage) {
	var p struct {
		Cwd string `json:"cwd"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		s.replyError(id, codeInvalidParams, "missing or invalid params")
		return
	}
	if !filepath.IsAbs(p.Cwd) {
		s.replyError(id, codeInvalidParams, "cwd must be an absolute path")
		return
	}
	sid, err := s.Backend.NewSession(s.ctx, p.Cwd)
	if err != nil {
		s.replyError(id, codeInternal, err.Error())
		return
	}
	s.mu.Lock()
	s.sessions[sid] = &session{id: sid}
	s.mu.Unlock()
	s.reply(id, map[string]any{"sessionId": sid})
}

// handlePrompt validates the request and starts the turn in its own
// goroutine so the message reader never blocks on a running prompt. Only one
// prompt may run per session at a time.
func (s *Server) handlePrompt(id *json.RawMessage, params json.RawMessage) {
	var p struct {
		SessionID string          `json:"sessionId"`
		Prompt    *[]contentBlock `json:"prompt"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil || p.SessionID == "" || p.Prompt == nil {
		s.replyError(id, codeInvalidParams, "missing or invalid params")
		return
	}
	s.mu.Lock()
	sess, ok := s.sessions[p.SessionID]
	s.mu.Unlock()
	if !ok {
		s.replyError(id, codeInvalidParams, "unknown session")
		return
	}
	sess.mu.Lock()
	if sess.active {
		sess.mu.Unlock()
		s.replyError(id, codeInvalidParams, "a prompt is already running for this session")
		return
	}
	text, err := promptText(*p.Prompt)
	if err != nil {
		sess.mu.Unlock()
		s.replyError(id, codeInvalidParams, err.Error())
		return
	}
	turnCtx, cancel := context.WithCancel(s.ctx)
	sess.active = true
	sess.cancel = cancel
	sess.mu.Unlock()

	s.turns.Add(1)
	go s.runTurn(sess, id, turnCtx, cancel, text)
}

// runTurn executes one prompt turn and answers the original request. A
// cancelled turn always answers with stopReason "cancelled", even when the
// backend returned an error because of the cancellation.
func (s *Server) runTurn(sess *session, id *json.RawMessage, turnCtx context.Context, cancel context.CancelFunc, text string) {
	defer s.turns.Done()
	defer cancel()
	stopReason, err := s.Backend.Prompt(turnCtx, sess.id, text, &updater{s: s, sess: sess})
	cancelled := turnCtx.Err() != nil
	// Free the session before answering: a client may send its next prompt
	// the moment it sees the answer.
	sess.mu.Lock()
	sess.active = false
	sess.cancel = nil
	sess.mu.Unlock()
	if cancelled {
		s.reply(id, map[string]any{"stopReason": "cancelled"})
		return
	}
	if err != nil {
		s.replyError(id, codeInternal, err.Error())
		return
	}
	s.reply(id, map[string]any{"stopReason": stopReason})
}

// handleCancel cancels the running turn of a session. Sessions without a
// running turn and unknown sessions are ignored; the notification gets no
// response.
func (s *Server) handleCancel(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	sess, ok := s.sessions[p.SessionID]
	s.mu.Unlock()
	if !ok {
		return
	}
	sess.mu.Lock()
	if sess.cancel != nil {
		sess.cancel()
	}
	sess.mu.Unlock()
}

// routeResponse delivers a client response to the matching pending
// permission request; responses with unknown ids are ignored.
func (s *Server) routeResponse(probe json.RawMessage, id json.RawMessage) {
	var permID int
	if err := json.Unmarshal(id, &permID); err != nil {
		return
	}
	s.mu.Lock()
	p, ok := s.pending[permID]
	if ok {
		delete(s.pending, permID)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	var res struct {
		Result json.RawMessage `json:"result"`
	}
	_ = json.Unmarshal(probe, &res)
	p.ch <- permResult{allowed: permissionAllowed(res.Result)}
}

// permissionAllowed reports whether a permission result selected allow-once.
// Every other outcome (reject-once, cancelled, unrecognized) denies.
func permissionAllowed(result json.RawMessage) bool {
	if len(result) == 0 {
		return false
	}
	var r struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return false
	}
	return r.Outcome.Outcome == "selected" && r.Outcome.OptionID == "allow-once"
}

// reply sends a success response, echoing the request id exactly as received
// (numbers stay numbers, strings stay strings).
func (s *Server) reply(id *json.RawMessage, result any) {
	msg := map[string]any{"jsonrpc": "2.0", "id": rawID(id), "result": result}
	_ = s.w.write(msg)
}

// replyError sends an error response, echoing the request id exactly.
func (s *Server) replyError(id *json.RawMessage, code int, message string) {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID(id),
		"error":   map[string]any{"code": code, "message": message},
	}
	_ = s.w.write(msg)
}

// rawID returns the raw JSON of a request id, or nil so it echoes as null.
func rawID(id *json.RawMessage) json.RawMessage {
	if id == nil {
		return nil
	}
	return *id
}

// sendUpdate emits one session/update notification for a session.
func (s *Server) sendUpdate(sessionID string, update map[string]any) {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update":    update,
		},
	}
	_ = s.w.write(msg)
}

// dropPending removes a permission request we no longer wait on.
func (s *Server) dropPending(permID int) {
	s.mu.Lock()
	delete(s.pending, permID)
	s.mu.Unlock()
}

// session tracks one conversation and the prompt turn running in it.
type session struct {
	id     string
	mu     sync.Mutex
	active bool
	cancel context.CancelFunc
}

// pendingPermission is one outstanding session/request_permission we sent;
// ch is buffered so delivering the answer never blocks the reader.
type pendingPermission struct {
	ch chan permResult
}

type permResult struct {
	allowed bool
	err     error
}

// updater forwards one turn's progress to the client.
type updater struct {
	s    *Server
	sess *session
}

// Message sends an agent_message_chunk update.
func (u *updater) Message(text string) {
	u.s.sendUpdate(u.sess.id, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": text},
	})
}

// ToolStart sends a tool_call update with status in_progress.
func (u *updater) ToolStart(id, title, kind string, paths []string, rawInput json.RawMessage) {
	update := map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    id,
		"title":         title,
		"kind":          kind,
		"status":        "in_progress",
	}
	if len(paths) > 0 {
		locations := make([]map[string]any, 0, len(paths))
		for _, path := range paths {
			locations = append(locations, map[string]any{"path": path})
		}
		update["locations"] = locations
	}
	if len(rawInput) > 0 {
		update["rawInput"] = rawInput
	}
	u.s.sendUpdate(u.sess.id, update)
}

// ToolEnd sends a tool_call_update with the final status.
func (u *updater) ToolEnd(id string, ok bool, text string) {
	status := "completed"
	if !ok {
		status = "failed"
	}
	update := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    id,
		"status":        status,
	}
	if text != "" {
		update["content"] = []map[string]any{{
			"type":    "content",
			"content": map[string]any{"type": "text", "text": text},
		}}
	}
	u.s.sendUpdate(u.sess.id, update)
}

// Permission sends a session/request_permission offering exactly allow_once
// and reject_once, then waits for the client's answer or ctx cancellation.
// Our requests use integer ids starting at 1.
func (u *updater) Permission(ctx context.Context, id, title, detail string) (bool, error) {
	permID := int(atomic.AddInt64(&u.s.nextPermID, 1))
	p := &pendingPermission{ch: make(chan permResult, 1)}
	u.s.mu.Lock()
	u.s.pending[permID] = p
	u.s.mu.Unlock()

	toolCall := map[string]any{"toolCallId": id, "title": title}
	if detail != "" {
		toolCall["content"] = []map[string]any{{
			"type":    "content",
			"content": map[string]any{"type": "text", "text": detail},
		}}
	}
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      permID,
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": u.sess.id,
			"toolCall":  toolCall,
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		},
	}
	_ = u.s.w.write(req)

	select {
	case res := <-p.ch:
		u.s.dropPending(permID)
		return res.allowed, res.err
	case <-ctx.Done():
		u.s.dropPending(permID)
		return false, ctx.Err()
	}
}

// contentBlock is one block of a session/prompt prompt.
type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	URI      string `json:"uri"`
	Resource *struct {
		URI  string  `json:"uri"`
		Text *string `json:"text"`
	} `json:"resource"`
}

// promptText renders prompt blocks into the text handed to the backend:
// blocks join with blank lines, a resource block becomes
// "File <uri>:\n<text>", and a resource link becomes "File: <uri>". Any
// other block type is an error.
func promptText(blocks []contentBlock) (string, error) {
	segments := make([]string, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			segments = append(segments, b.Text)
		case "resource":
			if b.Resource == nil || b.Resource.Text == nil {
				return "", errors.New("resource block has no text")
			}
			segments = append(segments, "File "+b.Resource.URI+":\n"+*b.Resource.Text)
		case "resource_link":
			segments = append(segments, "File: "+b.URI)
		default:
			return "", fmt.Errorf("unsupported prompt content type %q", b.Type)
		}
	}
	return strings.Join(segments, "\n\n"), nil
}

// lineWriter serializes protocol messages onto one writer: each message is
// marshalled to a single line, written under a mutex, and flushed.
type lineWriter struct {
	mu sync.Mutex
	w  *bufio.Writer
}

func (lw *lineWriter) write(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if _, err := lw.w.Write(line); err != nil {
		return err
	}
	if err := lw.w.WriteByte('\n'); err != nil {
		return err
	}
	return lw.w.Flush()
}
