// Package instructions loads project instruction files (AGENTS.md) so they
// can be appended to a model's system prompt.
//
// v1 limitation: callers pass the process working directory as the search
// start point; lt assumes it is invoked from within the project it operates
// on.
package instructions

import (
	"os"
	"path/filepath"
	"strings"
)

// readFileFunc is a seam for reading files, allowing tests to replace it.
var readFileFunc = os.ReadFile

// Header is the section header under which project instructions are appended
// to a system prompt.
const Header = "# Project instructions"

// maxBytes caps how much of an AGENTS.md file is injected.
const maxBytes = 32 * 1024

// Load walks up from startDir toward the filesystem root and returns the
// contents of the nearest AGENTS.md file found (nearest wins; multiple levels
// are not concatenated in v1). If none is found it returns "" and nil. Files
// larger than maxBytes are truncated and marked.
func Load(startDir string) (string, error) {
	dir := startDir
	for {
		data, err := readFileFunc(filepath.Join(dir, "AGENTS.md"))
		if err == nil {
			if len(data) > maxBytes {
				truncated := make([]byte, maxBytes+len("\n[... truncated ...]"))
				copy(truncated, data[:maxBytes])
				copy(truncated[maxBytes:], "\n[... truncated ...]")
				return string(truncated), nil
			}
			return string(data), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir { // reached filesystem root
			break
		}
		dir = parent
	}
	return "", nil
}

// AppendToSystemPrompt returns base with the project instructions found from
// startDir appended under Header. It is idempotent: if base already contains
// the section it is returned unchanged, so conversation histories built by an
// earlier turn are not double-injected. Errors from Load are ignored — a
// broken instructions file must not break the agent.
func AppendToSystemPrompt(base string, startDir string) string {
	if strings.Contains(base, Header) {
		return base
	}
	content, err := Load(startDir)
	if err != nil || content == "" {
		return base
	}
	return base + "\n\n" + Header + "\n\n" + content
}

// folderLine starts the line that names the folder.
const folderLine = "Your working directory is "

// WithFolder says in a system prompt which folder the agent works in, so it
// need not run a command to find out. A conversation that goes on in another
// folder gets the new one; otherwise the prompt stays the same, byte for byte,
// which keeps the server's prompt cache.
func WithFolder(base, dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// A folder's name can hold a line break; it must not add lines here.
	dir = strings.NewReplacer("\r", " ", "\n", " ").Replace(dir)
	line := folderLine + dir

	// Only the part before the project's own instructions is ours.
	own, rest := base, ""
	if i := strings.Index(base, "\n\n"+Header); i >= 0 {
		own, rest = base[:i], base[i:]
	}
	if i := strings.LastIndex("\n"+own, "\n"+folderLine); i >= 0 {
		end := len(own)
		if n := strings.IndexByte(own[i:], '\n'); n >= 0 {
			end = i + n
		}
		return own[:i] + line + own[end:] + rest
	}
	return own + "\n\n" + line + rest
}
