package checkpoint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
)

// gitRunner runs git on a temporary index, without the filters that the
// repository itself configures.
type gitRunner func(args ...string) (string, error)

// buildTreeIndex creates a temporary index outside the repository that holds
// the complete current working tree, and returns the repository top level,
// the absolute path of the temporary index, and a cleanup function that
// removes the temporary directory. Callers must invoke the cleanup function
// (typically with defer) before returning.
//
// The user's own index is never written: it is only copied into the
// temporary index (when it exists) so that git add -A sees the same
// tracked/untracked state. In a fresh repository the user's index does not
// exist yet, so the temporary index starts out absent and git creates it.
//
// Every command that touches the index has to go through run: even write-tree
// may read files again, and with them the filters the repository configures.
func buildTreeIndex(root string) (topLevel, indexPath string, run gitRunner, cleanup func(), err error) {
	filters, err := gitsafe.FilterArgs(context.Background(), root)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("read the git filters: %w", err)
	}
	topLevel, err = execGitFunc(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("git rev-parse --show-toplevel: %w", err)
	}
	topLevel = strings.TrimSpace(topLevel)
	tmpDir, err := os.MkdirTemp("", "lt-index-*")
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("create temp index dir: %w", err)
	}
	cleanup = func() { _ = removeAllFunc(tmpDir) }
	indexPath = filepath.Join(tmpDir, "index")
	// Seed the temporary index from the user's index, if it exists. The
	// path from --git-path may be relative to the directory git ran in.
	gitIndexPath, err := execGitFunc(root, "rev-parse", "--git-path", "index")
	if err != nil {
		cleanup()
		return "", "", nil, nil, fmt.Errorf("git rev-parse --git-path index: %w", err)
	}
	gitIndexPath = strings.TrimSpace(gitIndexPath)
	if !filepath.IsAbs(gitIndexPath) {
		gitIndexPath = filepath.Join(root, gitIndexPath)
	}
	data, rerr := readFileFunc(gitIndexPath)
	switch {
	case rerr == nil:
		if werr := writeFileFunc(indexPath, data, 0o644); werr != nil {
			cleanup()
			return "", "", nil, nil, fmt.Errorf("seed temp index: %w", werr)
		}
		// The copy keeps the original's time. Git compares it with the times
		// of the files to notice an edit made in the same second as the last
		// git add; with a newer time it would miss one that kept the size.
		if info, serr := os.Stat(gitIndexPath); serr == nil {
			mod := info.ModTime()
			if len(filters) > 0 {
				// The index holds what the filters made of the files. With a time
				// this old git trusts none of it and reads every file again.
				mod = time.Unix(1, 0)
			}
			_ = os.Chtimes(indexPath, mod, mod)
		}
	case !os.IsNotExist(rerr):
		cleanup()
		return "", "", nil, nil, fmt.Errorf("read user index: %w", rerr)
	}
	run = func(args ...string) (string, error) {
		return execGitEnvFunc(topLevel, []string{"GIT_INDEX_FILE=" + indexPath}, append(slices.Clone(filters), args...)...)
	}
	nested, err := nestedRepos(topLevel, run)
	if err != nil {
		cleanup()
		return "", "", nil, nil, err
	}
	// Stage the complete working tree into the temporary index.
	if _, err := run(append([]string{"add", "-A"}, nested...)...); err != nil {
		cleanup()
		return "", "", nil, nil, fmt.Errorf("git add -A: %w", err)
	}
	return topLevel, indexPath, run, cleanup, nil
}

// nestedRepos returns the pathspecs that keep git add out of the submodules
// in the index. To see whether one changed, git starts a second git in it,
// which runs the filters that the submodule's own configuration names. A
// checkpoint records only the commit of a submodule, never its files.
func nestedRepos(topLevel string, run gitRunner) ([]string, error) {
	out, err := run("ls-files", "--stage", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var specs []string
	for _, entry := range strings.Split(out, "\x00") {
		info, path, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(info, "160000 ") {
			continue
		}
		if _, err := os.Lstat(filepath.Join(topLevel, filepath.FromSlash(path), ".git")); err == nil {
			specs = append(specs, ":(top,literal,exclude)"+path)
		}
	}
	if specs == nil {
		return nil, nil
	}
	return append([]string{"--", "."}, specs...), nil
}

// captureGit creates a shadow-ref commit capturing the full working tree.
// All index work happens in a temporary index outside the repository, so the
// user's HEAD, branches, and index are never touched. The commit is stored
// in refs/lt/checkpoints/<session>/turn-<n>.
func (m *Manager) captureGit(turn int, ts time.Time) (string, error) {
	root := m.Root
	if root == "" {
		root = "."
	}
	topLevel, indexPath, run, cleanup, err := buildTreeIndex(root)
	if err != nil {
		return "", err
	}
	defer cleanup()
	// Write a tree object from the temporary index.
	treeHash, err := run("write-tree")
	if err != nil {
		return "", fmt.Errorf("git write-tree: %w", err)
	}
	if strings.TrimSpace(treeHash) == "" {
		return "", fmt.Errorf("git write-tree returned empty")
	}
	// Commit the tree so we can restore it later. The explicit identity
	// keeps captures working for users without a configured git identity.
	commitMsg := fmt.Sprintf("lt checkpoint: session=%s turn=%d\n", m.SessionID, turn)
	if raw, ok := rawFiles(topLevel, run); ok {
		commitMsg += "\n" + endingsNote(raw)
	}
	// In a file, because the note can be longer than a command line.
	msgPath := filepath.Join(filepath.Dir(indexPath), "message")
	if err := writeFileFunc(msgPath, []byte(commitMsg), 0o600); err != nil {
		return "", fmt.Errorf("write checkpoint message: %w", err)
	}
	commitHash, err := run(
		"-c", "user.name=lt", "-c", "user.email=lt@localhost",
		"commit-tree", treeHash, "-F", msgPath)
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

// restoreGit brings the working tree back to the tree recorded by a
// shadow-ref commit. All index work happens in a temporary index that first
// mirrors the current working tree, so git read-tree --reset -u rewrites
// changed files, re-creates deleted ones, and removes only files that were
// captured and are absent from the checkpoint. The user's HEAD, branches,
// and index are never touched, and ignored files are left alone.
func (m *Manager) restoreGit(commitHash string) error {
	root := m.Root
	if root == "" {
		root = "."
	}
	commitHash = strings.TrimSpace(commitHash)
	topLevel, _, run, cleanup, err := buildTreeIndex(root)
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := run("read-tree", "--reset", "-u", commitHash); err != nil {
		return fmt.Errorf("git read-tree: %w", err)
	}
	if err := restoreEndings(topLevel, run, commitHash); err != nil {
		return fmt.Errorf("restore line endings: %w", err)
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
