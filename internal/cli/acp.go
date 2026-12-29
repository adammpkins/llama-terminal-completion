package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"

	"github.com/adammpkins/llama-terminal-completion/internal/acp"
	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/spf13/cobra"
)

var acpCmd = &cobra.Command{
	Use:   "acp",
	Short: "Serve the agent to an editor such as Zed (experimental)",
	Long: `Serve the agent over the Agent Client Protocol on standard input and output.
The editor starts this command itself; there is nothing to type here.
This command is experimental.

The agent works in the folder the editor has open. Before it changes a file or
runs a command, the editor asks you.

Zed, in settings.json:
  "agent_servers": {
    "LlamaTerm": { "type": "custom", "command": "lt", "args": ["acp"] }
  }`,
	Args: cobra.NoArgs,
	RunE: runACP,
}

func init() {
	rootCmd.AddCommand(acpCmd)
}

func runACP(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	in, out := cmd.InOrStdin(), cmd.OutOrStdout()
	// Standard output carries the protocol, so nothing else may print to it.
	stdout := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = stdout }()

	b := &acpBackend{sessions: map[string]*acpSession{}}
	defer b.close()
	return (&acp.Server{Name: "LlamaTerm", Version: Version, Backend: b}).Serve(ctx, in, out)
}

// acpBackend runs lt's agent for the sessions of one editor.
type acpBackend struct {
	mu       sync.Mutex
	sessions map[string]*acpSession
}

// acpSession is one conversation about one folder. The server runs at most one
// prompt at a time in it.
type acpSession struct {
	rt      *agentRuntime
	agent   *agent.Agent
	undo    *checkpoint.Manager
	history []client.ChatMessage
	calls   int // tool calls so far, for their ids
}

func (b *acpBackend) NewSession(ctx context.Context, cwd string) (string, error) {
	dir := filepath.Clean(cwd)
	if info, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("opening the folder: %w", err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", dir)
	}
	rt, err := newAgentRuntimeIn(ctx, dir)
	if err != nil {
		return "", err
	}
	s := &acpSession{rt: rt, agent: rt.newAgent(), undo: checkpoint.NewManager(dir, "")}
	s.agent.Audit = auditLogger()
	s.history = []client.ChatMessage{{Role: "system", Content: agentSystemPrompt(rt.full)}}

	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		rt.cleanup()
		return "", err
	}
	id := hex.EncodeToString(raw)
	b.mu.Lock()
	b.sessions[id] = s
	b.mu.Unlock()
	return id, nil
}

func (b *acpBackend) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		s.rt.cleanup()
	}
}

func (b *acpBackend) Prompt(ctx context.Context, sessionID, text string, u acp.Updater) (string, error) {
	b.mu.Lock()
	s := b.sessions[sessionID]
	b.mu.Unlock()
	if s == nil {
		return "", errors.New("unknown session")
	}
	turn := &acpTurn{s: s, u: u, open: map[string][]string{}}
	undo := newCheckpointEmitter(turn.event, s.rt.full, s.undo)
	defer undo.finish()
	s.agent.Emit = undo.emit
	s.agent.Confirm = func(action, detail string) (bool, error) {
		title := action
		if action == "run_command" && shellrun.IsDangerous(detail) {
			title += ": This command may be dangerous."
		}
		return u.Permission(ctx, turn.last, title, detail)
	}

	history := append(s.history[:len(s.history):len(s.history)], client.ChatMessage{Role: "user", Content: text})
	if len(s.history) == 1 {
		history = s.rt.withProjectContext(ctx, history)
	}
	history, final, err := s.agent.RunTurn(ctx, history)
	// After a failure the last word may be a question nobody answered. The
	// next one would follow right behind it, which some models refuse.
	for len(history) > 1 && history[len(history)-1].Role == "user" {
		history = history[:len(history)-1]
	}
	s.history = history
	if !turn.said && strings.TrimSpace(final) != "" {
		u.Message(final)
	}

	var fe *agent.FailureError
	if errors.As(err, &fe) {
		switch fe.Code {
		case agent.FailureLoopStopped:
			return "max_turn_requests", nil
		case agent.FailureTruncatedContext:
			return "max_tokens", nil
		}
	}
	if err != nil {
		return "", err
	}
	return "end_turn", nil
}

// acpTurn translates the events of one turn.
type acpTurn struct {
	s    *acpSession
	u    acp.Updater
	open map[string][]string // ids of the calls without a result, by agent
	last string              // id of the newest call, the one a question is about
	said bool                // whether any text was sent
}

func (t *acpTurn) event(e agent.Event) {
	switch e.Kind {
	case agent.EventToken:
		if e.Token != "" {
			t.said = true
			t.u.Message(e.Token)
		}
	case agent.EventToolRequested:
		t.s.calls++
		t.last = fmt.Sprintf("call-%d", t.s.calls)
		t.open[e.Agent] = append(t.open[e.Agent], t.last)
		raw := e.RawArgs
		if !json.Valid(raw) {
			raw = nil
		}
		t.u.ToolStart(t.last, strings.TrimSpace(e.Tool+" "+e.Args), acpKind(e.Tool), t.paths(raw), raw)
	case agent.EventToolResult:
		ids := t.open[e.Agent]
		if len(ids) == 0 {
			return
		}
		t.open[e.Agent] = ids[1:]
		text := e.Result
		switch {
		case e.Declined:
			text = "Not allowed."
		case e.Err != nil && !strings.Contains(text, e.Err.Error()):
			text = strings.TrimSpace(text + "\n" + e.Err.Error())
		}
		t.u.ToolEnd(ids[0], e.Err == nil && !e.Declined, text)
	}
}

// paths returns the file a call is about, for editors that follow along.
func (t *acpTurn) paths(raw json.RawMessage) []string {
	var arg struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &arg) != nil || arg.Path == "" {
		return nil
	}
	if !filepath.IsAbs(arg.Path) {
		arg.Path = filepath.Join(t.s.rt.dir, arg.Path)
	}
	return []string{filepath.Clean(arg.Path)}
}

// acpKind is the protocol's word for what a tool does.
func acpKind(tool string) string {
	switch tool {
	case "read_file", "list_dir":
		return "read"
	case "grep", "glob", "web_search":
		return "search"
	case "write_file", "edit_file":
		return "edit"
	case "run_command":
		return "execute"
	case "web_fetch":
		return "fetch"
	default:
		return "other"
	}
}
