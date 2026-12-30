package checkpoint

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// captureSidecar walks the working root and copies file contents into a
// per-turn checkpoint directory, writing a manifest.json that records the
// relative path, SHA-256 hash, size, and permission bits of each captured
// file. Paths that exist but cannot be captured (non-regular files such as
// symlinks, files that could not be hashed or copied, directories that could
// not be read) are recorded in Manifest.Skipped instead of failing the
// capture; a restore must leave them alone.
//
// A folder over the limits is refused before anything is copied, and a capture
// that fails takes its half copy away again.
func (m *Manager) captureSidecar(turn int, ts time.Time) (ref string, err error) {
	root := m.Root
	if root == "" {
		root = "."
	}
	root = filepath.Clean(root)
	dir, err := checkpointDir(root, m.SessionID, turn)
	if err != nil {
		return "", err
	}
	filesDir := filepath.Join(dir, "files")
	walkRoot := root
	if filepath.Dir(root) != root {
		walkRoot = strings.TrimRight(root, string(filepath.Separator))
	}

	if !m.NoLimit {
		if err := m.checkSize(walkRoot); err != nil {
			return "", err
		}
	}
	// The turn number is unused, so what is there is the rest of a capture
	// that was cut off.
	if err := removeAllFunc(dir); err != nil {
		return "", fmt.Errorf("clear checkpoint dir: %w", err)
	}
	defer func() {
		if err != nil {
			_ = removeAllFunc(dir)
		}
	}()

	entries := []ManifestFile{}
	skipped := []string{}
	recordSkipped := func(rel string) {
		for _, s := range skipped {
			if s == rel {
				return
			}
		}
		skipped = append(skipped, rel)
	}
	err = walkDirFunc(walkRoot, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, path)
		if err != nil {
			// Record what we cannot read so a restore leaves it alone.
			recordSkipped(rel)
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			// Skip ignored directories (but always walk the root).
			if path != walkRoot && (shouldIgnore(name) || isStoreEntry(path, d)) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		// Skip ignored file names.
		if shouldIgnore(name) {
			return nil
		}
		if !isRegularFile(path, d) {
			recordSkipped(rel)
			return nil
		}
		hash, size, mode, err := statAndHashFile(path)
		if err != nil {
			recordSkipped(rel)
			return nil
		}
		dst := filepath.Join(filesDir, rel)
		if err := copyFile(path, dst); err != nil {
			// A single unreadable file must not fail the whole capture.
			recordSkipped(rel)
			return nil
		}
		entries = append(entries, ManifestFile{
			Path: rel,
			Hash: hash,
			Size: size,
			Mode: mode,
		})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %s: %w", root, err)
	}

	// Write the manifest.
	manifest := Manifest{
		SessionID: m.SessionID,
		Turn:      turn,
		Timestamp: ts,
		Files:     entries,
		Skipped:   skipped,
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := mkdirAllFunc(dir, 0o700); err != nil {
		return "", fmt.Errorf("create checkpoint dir: %w", err)
	}
	if err := writeJSON(manifestPath, manifest); err != nil {
		return "", fmt.Errorf("write manifest: %w", err)
	}
	// Return the turn directory name (e.g. "turn-3") as the Ref.
	return filepath.Base(dir), nil
}

// restoreSidecar reads a manifest and replays the file set: files in the
// manifest are written to their original paths (with their recorded modes),
// and any file on disk that is not in the manifest is removed. This handles
// modified, new, and deleted files. Paths listed in the manifest's Skipped
// list (and anything below a skipped directory) were never captured, so they
// are left alone.
func (m *Manager) restoreSidecar(ref string) error {
	root := m.Root
	if root == "" {
		root = "."
	}
	store, err := sidecarRoot(root, m.SessionID)
	if err != nil {
		return err
	}
	dir := filepath.Join(store, ref)
	manifestPath := filepath.Join(dir, "manifest.json")
	var manifest Manifest
	if err := readJSON(manifestPath, &manifest); err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	filesDir := filepath.Join(dir, "files")

	// Build a set of expected relative paths.
	expected := make(map[string]bool, len(manifest.Files))
	for _, f := range manifest.Files {
		expected[f.Path] = true
	}

	// Write all files from the checkpoint, then apply the recorded mode.
	// os.WriteFile does not change the mode of an existing file, so the
	// explicit chmod is needed; a zero mode means an old manifest.
	// Everything goes through os.Root, which refuses to leave the project by
	// way of "..", or of a link that was put in a folder's place since.
	project, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = project.Close() }()
	for _, f := range manifest.Files {
		if err := restoreFile(project, filesDir, f); err != nil {
			return fmt.Errorf("restore %s: %w", f.Path, err)
		}
	}

	// Remove files that exist on disk but are not in the manifest.
	// These are files created after the checkpoint (the "new" case in
	// reverse). Skipped paths were never captured, so keep them and
	// everything below a skipped directory.
	walkRoot := strings.TrimRight(root, string(filepath.Separator))
	err = walkDirFunc(walkRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != walkRoot && (shouldIgnore(name) || isStoreEntry(path, d)) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if shouldIgnore(name) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		if expected[rel] || isSkipped(rel, manifest.Skipped) {
			return nil
		}
		// File exists on disk but not in manifest — delete it.
		return os.Remove(path)
	})
	if err != nil {
		return fmt.Errorf("cleanup during restore: %w", err)
	}
	return nil
}

// restoreFile writes one captured file back with its recorded mode.
func restoreFile(project *os.Root, filesDir string, f ManifestFile) error {
	if !filepath.IsLocal(f.Path) {
		return fmt.Errorf("the path leaves the project")
	}
	data, err := readFileFunc(filepath.Join(filesDir, f.Path))
	if err != nil {
		return err
	}
	if info, err := project.Lstat(f.Path); err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			// A link took the file's place; do not write through it.
			if err := project.Remove(f.Path); err != nil {
				return err
			}
		case info.Mode().IsRegular() && info.Mode().Perm()&0o200 == 0:
			// A read-only target cannot be rewritten.
			_ = project.Chmod(f.Path, 0o644)
		}
	}
	if err := project.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	if err := project.WriteFile(f.Path, data, 0o644); err != nil {
		return err
	}
	mode := os.FileMode(f.Mode).Perm()
	if mode == 0 {
		mode = 0o644
	}
	return project.Chmod(f.Path, mode)
}

// isStoreEntry is isStore for a folder met while walking.
func isStoreEntry(path string, d fs.DirEntry) bool {
	info, err := d.Info()
	return err == nil && isStore(path, info)
}

// isSkipped reports whether rel is a skipped path or lies below a skipped
// directory.
func isSkipped(rel string, skipped []string) bool {
	for _, s := range skipped {
		if rel == s || strings.HasPrefix(rel, s+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// statAndHashFile returns the SHA-256 hash, size, and permission bits of a
// file.
func statAndHashFile(path string) (string, int64, uint32, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, 0, err
	}
	hash, size, err := sha256File(path)
	if err != nil {
		return "", 0, 0, err
	}
	return hash, size, uint32(info.Mode().Perm()), nil
}

// listSidecar enumerates sidecar checkpoints by reading subdirectories.
func (m *Manager) listSidecar() ([]Checkpoint, error) {
	root := m.Root
	if root == "" {
		root = "."
	}
	sidecar, err := sidecarRoot(root, m.SessionID)
	if err != nil {
		return nil, err
	}
	entries, err := readDirFunc(sidecar)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var result []Checkpoint
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		turn := parseTurnFromDir(e.Name())
		if turn < 0 {
			continue
		}
		manifestPath := filepath.Join(sidecar, e.Name(), "manifest.json")
		var manifest Manifest
		if err := readJSON(manifestPath, &manifest); err != nil {
			continue // skip corrupted checkpoints
		}
		result = append(result, Checkpoint{
			SessionID: m.SessionID,
			Turn:      turn,
			Backend:   BackendSidecar,
			Ref:       e.Name(),
			Timestamp: manifest.Timestamp,
		})
	}
	return sortCheckpointsNewestFirst(result), nil
}

// shouldIgnore reports whether a directory or file name should be skipped.
func shouldIgnore(name string) bool {
	return defaultIgnoreDirs[name]
}

// isRegularFile reports whether path refers to a regular file (not a symlink,
// device file, etc.).
func isRegularFile(path string, d fs.DirEntry) bool {
	if d == nil {
		info, err := os.Lstat(path)
		if err != nil {
			return false
		}
		return !info.IsDir() && (info.Mode().Perm()&os.ModeSymlink) == 0
	}
	info, err := d.Info()
	if err != nil {
		return false
	}
	mode := info.Mode()
	return mode.IsRegular()
}
