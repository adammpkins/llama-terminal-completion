// Package checkpoint implements git shadow-ref and sidecar file-snapshot
// checkpointing for LlamaTerm agent sessions. It captures the working-tree
// state before/after mutating agent turns so users can undo changes.
//
// Inside git repositories, checkpoints are stored as shadow refs under
// refs/lt/checkpoints/<session>/<turn-N>. Outside repositories, a sidecar
// layout under .lt/checkpoints/<session>/turn-N/ (with a manifest.json) is
// used instead.
package checkpoint

import (
	"path/filepath"
	"time"
)

// Backend identifies the storage mechanism for a checkpoint.
type Backend string

const (
	// BackendGit stores checkpoints as shadow refs in the git repository.
	BackendGit Backend = "git"
	// BackendSidecar stores checkpoints as file snapshots outside git.
	BackendSidecar Backend = "sidecar"
)

// Checkpoint describes a single saved working-tree state.
type Checkpoint struct {
	SessionID string    `json:"session_id"`
	Turn      int       `json:"turn"`
	Backend   Backend   `json:"backend"`
	Ref       string    `json:"ref"` // git commit hash or sidecar turn dir name
	Timestamp time.Time `json:"timestamp"`
}

// Manifest is the sidecar checkpoint metadata stored as manifest.json.
// Skipped lists paths that exist but were not captured (non-regular files
// such as symlinks, files that could not be hashed or copied, and
// directories that could not be read); a restore must leave them alone.
type Manifest struct {
	SessionID string         `json:"session_id"`
	Turn      int            `json:"turn"`
	Timestamp time.Time      `json:"timestamp"`
	Files     []ManifestFile `json:"files"`
	Skipped   []string       `json:"skipped,omitempty"`
}

// ManifestFile records one captured file.
type ManifestFile struct {
	Path string `json:"path"`           // path relative to the working root
	Hash string `json:"hash"`           // SHA-256 hex of file content
	Size int64  `json:"size"`           // byte length
	Mode uint32 `json:"mode,omitempty"` // permission bits (0 = old manifest)
}

// defaultIgnoreDirs is the set of directory/file names to skip when walking
// for sidecar snapshots.
var defaultIgnoreDirs = map[string]bool{
	".git":          true,
	".lt":           true,
	"node_modules":  true,
	".DS_Store":     true,
	"Thumbs.db":     true,
	"venv":          true,
	".venv":         true,
	"__pycache__":   true,
	".pytest_cache": true,
	"bin":           true,
	"dist":          true,
	"build":         true,
	"target":        true,
	".hg":           true,
	".svn":          true,
	".idea":         true,
	".vscode":       true,
	".tox":          true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	"coverage":      true,
	".coverage":     true,
	".angular":      true,
	".cache":        true,
}

// MaxRetention is the default number of checkpoints to keep per session.
const MaxRetention = 100

// sidecarRoot returns the .lt/checkpoints directory for the given root and
// session. It lives inside the working directory so checkpoints travel with
// the project.
func sidecarRoot(root, session string) string {
	return filepath.Join(root, ".lt", "checkpoints", session)
}

// checkpointDir returns the directory for a single turn's checkpoint.
func checkpointDir(root, session string, turn int) string {
	return filepath.Join(sidecarRoot(root, session), dirNameForTurn(turn))
}

func dirNameForTurn(turn int) string {
	return "turn-" + itoa(turn)
}

// itoa converts a non-negative int to its decimal string representation.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
