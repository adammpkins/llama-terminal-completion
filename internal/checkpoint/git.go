package checkpoint

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// captureGit creates a shadow-ref commit capturing the full working tree.
// It stages all changes, writes a tree object, commits it, and stores the
// commit hash in refs/lt/checkpoints/<session>/turn-<n>.
func (m *Manager) captureGit(turn int, ts time.Time) (string, error) {
	root := m.Root
	if root == "" {
		root = "."
	}
	// Stage everything so the tree reflects the current working state.
	if _, err := execGitFunc(root, "add", "-A"); err != nil {
		return "", fmt.Errorf("git add -A: %w", err)
	}
	// Write a tree object from the current index.
	treeHash, err := execGitFunc(root, "write-tree")
	if err != nil {
		return "", fmt.Errorf("git write-tree: %w", err)
	}
	if strings.TrimSpace(treeHash) == "" {
		return "", fmt.Errorf("git write-tree returned empty")
	}
	// Commit the tree so we can restore it later.
	commitMsg := fmt.Sprintf("lt checkpoint: session=%s turn=%d", m.SessionID, turn)
	commitHash, err := execGitFunc(root, "commit-tree", treeHash, "-m", commitMsg)
	if err != nil {
		return "", fmt.Errorf("git commit-tree: %w", err)
	}
	commitHash = strings.TrimSpace(commitHash)
	if commitHash == "" {
		return "", fmt.Errorf("git commit-tree returned empty")
	}
	// Store as a shadow ref.
	ref := gitRef(m.SessionID, turn)
	if _, err := execGitFunc(root, "update-ref", ref, commitHash); err != nil {
		return "", fmt.Errorf("git update-ref %s: %w", ref, err)
	}
	return commitHash, nil
}

// restoreGit checks out the tree recorded by a shadow-ref commit, handling
// modified, new, and deleted files. It resets the working tree + index and
// then removes any untracked files that weren't part of the checkpoint.
func (m *Manager) restoreGit(commitHash string) error {
	root := m.Root
	if root == "" {
		root = "."
	}
	commitHash = strings.TrimSpace(commitHash)
	// reset --hard brings the working tree and index back to the commit,
	// restoring modified and deleted tracked files.
	if _, err := execGitFunc(root, "reset", "--hard", commitHash); err != nil {
		return fmt.Errorf("git reset --hard: %w", err)
	}
	// Remove untracked files (new files created after the checkpoint).
	if _, err := execGitFunc(root, "clean", "-fd"); err != nil {
		return fmt.Errorf("git clean -fd: %w", err)
	}
	return nil
}

// listGit enumerates all shadow-ref checkpoints for the session via
// git for-each-ref.
func (m *Manager) listGit() ([]Checkpoint, error) {
	root := m.Root
	if root == "" {
		root = "."
	}
	prefix := refPrefix(m.SessionID)
	out, err := execGitFunc(root, "for-each-ref",
		"--format=%(objectname)%09%(refname)%09%(committerdate:raw)",
		prefix)
	if err != nil {
		if strings.TrimSpace(out) == "" {
			return nil, nil
		}
		return nil, err
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return nil, nil
	}
	var result []Checkpoint
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x09", 3)
		if len(parts) < 3 {
			continue
		}
		commitHash := parts[0]
		refName := parts[1]
		// refName looks like refs/lt/checkpoints/<session>/turn-<n>
		var turn int
		if idx := strings.LastIndex(refName, "/turn-"); idx >= 0 {
			turn = parseTurnFromDir("turn-" + refName[idx+len("/turn-"):])
		}
		if turn < 0 {
			continue
		}
		ts := parseGitRawDate(parts[2])
		result = append(result, Checkpoint{
			SessionID: m.SessionID,
			Turn:      turn,
			Backend:   BackendGit,
			Ref:       commitHash,
			Timestamp: ts,
		})
	}
	return sortCheckpointsNewestFirst(result), nil
}

// parseGitRawDate parses "1703170800 +0000" (git committerdate:raw format)
// into a time.Time. Falls back to time.Now on parse failure.
func parseGitRawDate(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Now()
	}
	parts := strings.SplitN(raw, " ", 2)
	secs, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Now()
	}
	return time.Unix(secs, 0).In(time.Local)
}
