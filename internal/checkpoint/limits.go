package checkpoint

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Outside a repository a checkpoint is a copy of the whole folder. These
// limits keep a chat that was started in the wrong place from copying a home
// folder or a disk.
const (
	DefaultMaxFiles      = 5000
	DefaultMaxBytes      = 100 << 20
	DefaultMaxTotalBytes = 1 << 30
)

var (
	// ErrTooBig means that the folder is over the limits for a copy.
	ErrTooBig = errors.New("the folder is too big to copy")
	// ErrHome means that the folder is no project: it holds the home folder.
	ErrHome = errors.New("this is your home folder, or a folder above it")
)

// userHomeDirFunc is overridable in tests.
var userHomeDirFunc = os.UserHomeDir

// orDefault returns limit, or def when it is not set.
func orDefault(limit, def int64) int64 {
	if limit > 0 {
		return limit
	}
	return def
}

// checkSize refuses a folder that must not be copied. It only counts, so
// nothing has been written when it says no.
func (m *Manager) checkSize(root string) error {
	if holdsHome(root) {
		return ErrHome
	}
	maxFiles, maxBytes := orDefault(int64(m.MaxFiles), DefaultMaxFiles), orDefault(m.MaxBytes, DefaultMaxBytes)
	var files, bytes int64
	return walkDirFunc(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // the copy records it as skipped
		}
		if d.IsDir() {
			if path != root && (shouldIgnore(d.Name()) || isStoreEntry(path, d)) {
				return filepath.SkipDir
			}
			return nil
		}
		if shouldIgnore(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files++
		bytes += info.Size()
		if files > maxFiles || bytes > maxBytes {
			return ErrTooBig
		}
		return nil
	})
}

// holdsHome reports whether root is the home folder, lies above it, or is the
// root of a disk.
func holdsHome(root string) bool {
	root = realPath(root)
	if filepath.Dir(root) == root {
		return true
	}
	home, err := userHomeDirFunc()
	if err != nil || home == "" {
		return false
	}
	home = realPath(home)
	if runtime.GOOS == "windows" {
		root, home = strings.ToLower(root), strings.ToLower(home)
	}
	rel, err := filepath.Rel(root, home)
	return err == nil && filepath.IsLocal(rel)
}

// realPath is the absolute path without links, as far as they can be read.
func realPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return path
}

// pruneSize drops the oldest sidecar checkpoints while their copies take more
// than the total allowed. The newest always stays. cps is newest first.
func (m *Manager) pruneSize(cps []Checkpoint) {
	store, err := sidecarRoot(m.Root, m.SessionID)
	if err != nil {
		return
	}
	limit := orDefault(m.MaxTotalBytes, DefaultMaxTotalBytes)
	var total int64
	for i, c := range cps {
		if c.Backend != BackendSidecar {
			continue
		}
		dir := filepath.Join(store, c.Ref)
		var manifest Manifest
		if err := readJSON(filepath.Join(dir, "manifest.json"), &manifest); err == nil {
			for _, f := range manifest.Files {
				total += f.Size
			}
		}
		if i > 0 && total > limit {
			_ = removeAllFunc(dir)
		}
	}
}
