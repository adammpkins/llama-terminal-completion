package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// inside reports whether path is root or lies below it, going by the text.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// followLinks returns the path that abs, which lies below the workspace root,
// really leads to. A repository can contain a link to any place, so a link
// that leaves the workspace is refused.
func (w *Workspace) followLinks(abs string) (string, error) {
	root := filepath.Clean(w.Root)
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	at := realRoot
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue // not there yet, or not a link
		}
		if at, err = filepath.EvalSymlinks(at); err != nil {
			return "", fmt.Errorf("broken link: %w", err)
		}
		if !inside(realRoot, at) {
			return "", fmt.Errorf("a link leads outside the workspace")
		}
	}
	return at, nil
}

// shortGitName matches the 8.3 name Windows gives a .git folder.
var shortGitName = regexp.MustCompile(`^git~[0-9]+$`)

// isGitName reports whether a path component names .git, in any spelling that
// a file system takes for it.
func isGitName(part string) bool {
	part, _, _ = strings.Cut(strings.ToLower(part), ":") // NTFS streams
	part = strings.TrimRight(part, ". ")
	return part == ".git" || shortGitName.MatchString(part)
}

// resolveWrite is resolve for tools that change files. The .git folder is off
// limits: its configuration and hooks name programs that git runs later, so
// writing there amounts to running commands.
func (w *Workspace) resolveWrite(path string) (string, error) {
	abs, err := w.resolve(path)
	if err != nil {
		return "", err
	}
	check := []string{abs}
	if real, err := w.followLinks(abs); err == nil {
		check = append(check, real)
	}
	for _, p := range check {
		root := filepath.Clean(w.Root)
		if real, err := filepath.EvalSymlinks(root); err == nil && p != abs {
			root = real
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			rel = p
		}
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if isGitName(part) {
				return "", fmt.Errorf("path %q is inside a .git folder, which the file tools do not change", path)
			}
		}
	}
	return abs, nil
}
