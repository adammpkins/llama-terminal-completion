package checkpoint

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// notInRef matches what git allows in no ref name, beyond the characters that
// file names cannot have either.
var notInRef = regexp.MustCompile(`[\x00-\x20\x7f~^\[]|\.\.|@\{|^\.|\.$|\.lock$`)

// refName turns the name of a session into one that fits into a git ref.
// Without that no checkpoint of it would be saved.
func refName(session string) string { return notInRef.ReplaceAllString(session, "_") }

// OtherSessions names the other sessions that have checkpoints of this folder.
// It is a hint for the user, so what cannot be read is left out.
func (m *Manager) OtherSessions() []string {
	var names []string
	own := m.SessionID
	if m.isGitRepo() {
		own = refName(own)
		root := m.Root
		if root == "" {
			root = "."
		}
		out, err := execGitFunc(root, "for-each-ref", "--format=%(refname)", "refs/lt/checkpoints/")
		if err != nil {
			return nil
		}
		for _, ref := range strings.Fields(out) {
			name, _, _ := strings.Cut(strings.TrimPrefix(ref, "refs/lt/checkpoints/"), "/")
			names = append(names, name)
		}
	} else {
		dir, err := sidecarRoot(m.Root, m.SessionID)
		if err != nil {
			return nil
		}
		entries, err := readDirFunc(filepath.Dir(dir))
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
	}
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(n string) bool { return n == own })
}
