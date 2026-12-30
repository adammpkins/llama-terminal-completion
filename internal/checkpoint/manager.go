package checkpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
)

// execGitFunc runs a git command in the given directory and returns trimmed
// stdout. Overridable in tests to avoid requiring a real git binary.
var execGitFunc = defaultExecGit

// execGitEnvFunc runs a git command in the given directory with extra
// environment variables and returns trimmed stdout.
var execGitEnvFunc = defaultExecGitEnv

// Injectable file-system seams (mirror the pattern in sessions.go, rag, etc.).
var (
	mkdirAllFunc  = os.MkdirAll
	writeFileFunc = os.WriteFile
	readFileFunc  = os.ReadFile
	removeAllFunc = os.RemoveAll
	readDirFunc   = os.ReadDir
	walkDirFunc   = filepath.WalkDir
	nowFunc       = time.Now
)

// defaultExecGit runs git with explicit arguments (no shell) so it works
// cross-platform, including Windows via Git for Windows.
func defaultExecGit(dir string, args ...string) (string, error) {
	return defaultExecGitEnv(dir, nil, args...)
}

// defaultExecGitEnv runs git in dir with explicit arguments (no shell) and,
// when env is not empty, the process environment plus the given variables.
func defaultExecGitEnv(dir string, env []string, args ...string) (string, error) {
	cmd := gitsafe.Command(context.Background(), dir, args...)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return stderr, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Manager orchestrates checkpoint capture, restore, listing, and pruning for a
// single working directory + session pair.
type Manager struct {
	Root      string // working directory (cwd at capture time)
	SessionID string // session name (sanitized)

	// Limits for copies outside git; 0 means the default.
	MaxFiles      int
	MaxBytes      int64 // of one checkpoint
	MaxTotalBytes int64 // of all checkpoints of the session
	// NoLimit copies any folder, for when the user asked for it.
	NoLimit bool
	// OffSaid is for the caller: the user knows that there is no undo here.
	OffSaid bool
}

// NewManager creates a Manager for the given working directory and session.
func NewManager(root, session string) *Manager {
	if session == "" {
		session = "default"
	}
	return &Manager{Root: root, SessionID: session}
}

// isGitRepo reports whether root is inside a git work tree.
func (m *Manager) isGitRepo() bool {
	root := m.Root
	if root == "" {
		root = "."
	}
	out, err := execGitFunc(root, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) == "true" && gitsafe.OwnWorkTree(context.Background(), root)
}

// Capture snapshots the current working tree. If inside a git repo, a shadow
// ref is created; otherwise a sidecar directory is populated. The next
// sequential turn number is assigned automatically.
func (m *Manager) Capture() (*Checkpoint, error) {
	turn, err := m.nextTurn()
	if err != nil {
		return nil, err
	}
	turn++ // assign the next sequential turn number
	ts := nowFunc()
	if m.isGitRepo() {
		ref, err := m.captureGit(turn, ts)
		if err != nil {
			return nil, err
		}
		return &Checkpoint{
			SessionID: m.SessionID,
			Turn:      turn,
			Backend:   BackendGit,
			Ref:       ref,
			Timestamp: ts,
		}, nil
	}
	ref, err := m.captureSidecar(turn, ts)
	if err != nil {
		return nil, err
	}
	return &Checkpoint{
		SessionID: m.SessionID,
		Turn:      turn,
		Backend:   BackendSidecar,
		Ref:       ref,
		Timestamp: ts,
	}, nil
}

// Restore brings the working tree back to the state recorded by the checkpoint
// identified by turn. It handles modified, new, and deleted files.
func (m *Manager) Restore(turn int) error {
	cps, err := m.checkpoints()
	if err != nil {
		return err
	}
	var target *Checkpoint
	for i := range cps {
		if cps[i].Turn == turn {
			target = &cps[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("no checkpoint found for turn %d", turn)
	}
	if target.Backend == BackendGit {
		return m.restoreGit(target.Ref)
	}
	return m.restoreSidecar(target.Ref)
}

// Delete removes a single checkpoint identified by turn. This is used to
// discard a pre-turn snapshot taken before a non-mutating agent turn.
func (m *Manager) Delete(turn int) error {
	cps, err := m.checkpoints()
	if err != nil {
		return err
	}
	var target *Checkpoint
	for i := range cps {
		if cps[i].Turn == turn {
			target = &cps[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("no checkpoint found for turn %d", turn)
	}
	if target.Backend == BackendGit {
		_, err := execGitFunc(m.Root, "update-ref", "-d", gitRef(m.SessionID, target.Turn))
		return err
	}
	store, err := sidecarRoot(m.Root, m.SessionID)
	if err != nil {
		return err
	}
	return removeAllFunc(filepath.Join(store, target.Ref))
}

// List returns all checkpoints for the current session, sorted newest first.
func (m *Manager) List() ([]Checkpoint, error) {
	return m.checkpoints()
}

// Prune keeps only the maxCount most recent checkpoints for the session,
// deleting the rest. Copies outside git are also kept within a total size.
func (m *Manager) Prune(maxCount int) error {
	if maxCount <= 0 {
		maxCount = MaxRetention
	}
	cps, err := m.checkpoints()
	if err != nil {
		return err
	}
	// checkpoints are sorted newest-first; prune everything beyond maxCount
	keep := cps[:min(len(cps), maxCount)]
	m.pruneSize(keep)
	for _, c := range cps[len(keep):] {
		if c.Backend == BackendGit {
			_, _ = execGitFunc(m.Root, "update-ref", "-d", gitRef(m.SessionID, c.Turn))
		} else if store, err := sidecarRoot(m.Root, m.SessionID); err == nil {
			_ = removeAllFunc(filepath.Join(store, c.Ref))
		}
	}
	return nil
}

// checkpoints lists all checkpoints for the session.
func (m *Manager) checkpoints() ([]Checkpoint, error) {
	if m.isGitRepo() {
		return m.listGit()
	}
	return m.listSidecar()
}

// nextTurn returns the highest existing turn number for the session (0 if none).
func (m *Manager) nextTurn() (int, error) {
	cps, err := m.checkpoints()
	if err != nil {
		return 0, err
	}
	max := 0
	for _, c := range cps {
		if c.Turn > max {
			max = c.Turn
		}
	}
	return max, nil
}

// gitRef returns the shadow ref name for a session + turn.
func gitRef(session string, turn int) string {
	return fmt.Sprintf("refs/lt/checkpoints/%s/turn-%d", refName(session), turn)
}

// refPrefix returns the directory portion of the shadow ref (for for-each-ref).
func refPrefix(session string) string {
	return fmt.Sprintf("refs/lt/checkpoints/%s/", refName(session))
}

// sha256File computes the SHA-256 hash of a file's content.
func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// copyFile copies content from src to dst, creating parent dirs. dst lies in
// the user's config folder and may hold copies of private files.
func copyFile(src, dst string) error {
	data, err := readFileFunc(src)
	if err != nil {
		return err
	}
	if err := mkdirAllFunc(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return writeFileFunc(dst, data, 0o600)
}

// parseTurnFromDir parses "turn-N" into N.
func parseTurnFromDir(name string) int {
	const prefix = "turn-"
	if !strings.HasPrefix(name, prefix) {
		return -1
	}
	rest := name[len(prefix):]
	turn := 0
	for _, ch := range rest {
		if ch < '0' || ch > '9' {
			return -1
		}
		turn = turn*10 + int(ch-'0')
	}
	return turn
}

// sortCheckpointsNewestFirst sorts checkpoints by Turn descending.
func sortCheckpointsNewestFirst(cps []Checkpoint) []Checkpoint {
	sort.Slice(cps, func(i, j int) bool {
		if cps[i].Timestamp.Equal(cps[j].Timestamp) {
			return cps[i].Turn > cps[j].Turn
		}
		return cps[i].Timestamp.After(cps[j].Timestamp)
	})
	return cps
}

// writeJSON marshals v and writes it to path.
func writeJSON(path string, v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileFunc(path, data, 0o600)
}

// readJSON reads and unmarshals JSON from path.
func readJSON(path string, v interface{}) error {
	data, err := readFileFunc(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
