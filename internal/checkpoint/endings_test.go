package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
)

// An undo gives back the bytes that were there, whatever git is set to do
// with line endings.
func TestGitRestoreKeepsLineEndings(t *testing.T) {
	for _, tc := range []struct{ name, autocrlf, attributes string }{
		{"autocrlf true", "true", ""},
		{"autocrlf input", "input", ""},
		{"autocrlf false", "false", ""},
		{"attributes auto", "false", "* text=auto\n"},
		{"attributes eol crlf", "false", "*.txt text eol=crlf\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := committedRepo(t)
			git(t, root, "config", "core.autocrlf", tc.autocrlf)
			if tc.attributes != "" {
				writeFile(t, root, ".gitattributes", tc.attributes)
			}
			files := map[string]string{
				"unix.txt":      "one\ntwo\n",
				"windows.txt":   "one\r\ntwo\r\n",
				"deleted.txt":   "gone\ntoo\n",
				"deleted-w.txt": "gone\r\ntoo\r\n",
				"flipped.txt":   "same\r\ntext\r\n",
				"näme ü.txt":    "one\ntwo\n",
				"data.bin":      "a\x00b\nc\r\n",
				"empty.txt":     "",
				"untouched.txt": "left\r\nalone\r\n",
			}
			for name, content := range files {
				writeFile(t, root, name, content)
			}
			git(t, root, "add", "unix.txt", "windows.txt")
			before := userState(t, root)

			m := NewManager(root, "endings")
			cp, err := m.Capture()
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, root, "unix.txt", "changed\n")
			writeFile(t, root, "windows.txt", "changed\r\n")
			writeFile(t, root, "flipped.txt", "same\ntext\n")
			writeFile(t, root, "näme ü.txt", "changed\n")
			writeFile(t, root, "data.bin", "x\x00y\n")
			for _, name := range []string{"deleted.txt", "deleted-w.txt"} {
				if err := os.Remove(filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Restore(cp.Turn); err != nil {
				t.Fatal(err)
			}
			for name, content := range files {
				got, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || string(got) != content {
					t.Errorf("%s = %q (%v), want %q", name, got, err, content)
				}
			}
			if after := userState(t, root); after != before {
				t.Errorf("the user's repository changed:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestParseEndings(t *testing.T) {
	raw := map[string]bool{"a": true, "b": true, "c d\n\"e": false}
	mostly, except, ok := parseEndings("lt checkpoint: x\n\n" + endingsNote(raw))
	if !ok || !mostly || len(except) != 1 || !except["c d\n\"e"] {
		t.Errorf("got %v %v %v", mostly, except, ok)
	}
	if _, _, ok := parseEndings("lt checkpoint: session=x turn=1"); ok {
		t.Error("an old checkpoint has no note")
	}
}

// Git trusts a file's size and time. An edit of the same length in the same
// second as the last git add must still be captured.
func TestGitCaptureSeesAnEditInTheSameSecond(t *testing.T) {
	root := committedRepo(t)
	m := NewManager(root, "racy")
	for i, word := range []string{"aaa\n", "bbb\n", "ccc\n", "ddd\n"} {
		writeFile(t, root, "a.txt", word)
		git(t, root, "add", "a.txt")
		edited := []string{"111\n", "222\n", "333\n", "444\n"}[i]
		writeFile(t, root, "a.txt", edited)
		cp, err := m.Capture()
		if err != nil {
			t.Fatal(err)
		}
		if got := git(t, root, "show", cp.Ref+":a.txt"); got+"\n" != edited {
			t.Errorf("captured %q, want %q", got, edited)
		}
	}
}
