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
