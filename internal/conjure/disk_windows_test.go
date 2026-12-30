package conjure

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsJunctions(t *testing.T) {
	list := tree(t, map[string]string{"real/f.txt": "1\n", "repo/.git/config": "[core]\n", "a/x": "x"})
	junction := func(at, to string) {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
			t.Skipf("no junctions: %v %s", err, out)
		}
	}
	junction("way", "real")
	junction("innocent", `repo\.git`)
	u := Undo{Dir: t.TempDir()}
	before := list()
	if err := do(t, u, `function main(a) { write(a[0], "x") }`, "innocent/config"); err == nil || !strings.Contains(err.Error(), "version control") {
		t.Errorf("wrote into .git through a junction: %v", err)
	}
	if err := do(t, u, `function main(a) { write(a[0], "1"); write(a[1], "2") }`, "real/f.txt", "way/f.txt"); err == nil {
		t.Error("one file was written under two names")
	}
	_, changes, err := RunWrite(context.Background(), `function main(a) { write(a[0], "2") }`, []string{"way/f.txt"}, "", Disk{})
	if err != nil || filepath.Base(filepath.Dir(changes[0].Path)) != "real" {
		t.Errorf("%+v %v", changes, err)
	}
	// A folder that turns into a junction after the question.
	_, changes, err = RunWrite(context.Background(), `function main(a) { write(a[0], "2"); write("a/new", "2") }`, []string{"a/x"}, "", Disk{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("a", "b"); err != nil {
		t.Fatal(err)
	}
	junction("a", "b")
	if err := Apply(changes, "x", u); err == nil {
		t.Error("followed a junction that was not there before")
	}
	if err := os.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("b", "a"); err != nil {
		t.Fatal(err)
	}
	wantTree(t, list(), before)
}

func TestWindowsKeepsTheFile(t *testing.T) {
	list := tree(t, map[string]string{"long name with spaces.txt": "b\n", "locked": "1\n", "first": "1\n"})
	u := Undo{Dir: t.TempDir()}
	const name = "long name with spaces.txt"
	// Streams, access rights and attributes belong to the file and stay.
	if err := os.WriteFile(name+":mark", []byte("kept"), 0o600); err != nil {
		t.Skip("no streams: ", err)
	}
	if out, err := exec.Command("icacls", name, "/grant", "*S-1-1-0:(R)").CombinedOutput(); err != nil {
		t.Skipf("icacls: %v %s", err, out)
	}
	rights := func() string {
		sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		return sd.String()
	}
	was := rights()
	if err := do(t, u, `function main(a) { write(a[0], "c") }`, name); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(name + ":mark"); err != nil || string(b) != "kept" {
		t.Errorf("stream: %q %v", b, err)
	}
	if now := rights(); now != was || !strings.Contains(now, ";WD)") {
		t.Errorf("rights %s, were %s", now, was)
	}

	// The short name is another name of the same file.
	long, _ := windows.UTF16PtrFromString(name)
	buf := make([]uint16, 300)
	if n, err := windows.GetShortPathName(long, &buf[0], 300); err == nil && n > 0 && windows.UTF16ToString(buf) != name {
		s := windows.UTF16ToString(buf)
		if err := do(t, u, `function main(a) { write(a[0], "1"); write(a[1], "2") }`, name, s); err == nil {
			t.Error("one file was written under its short name too")
		}
		if err := do(t, u, `function main(a) { write(a[1], "2") }`, "first", "other", s); err == nil && list()[name] != "c\n" {
			t.Error("a short name reached a file nobody named")
		}
	}

	// Another program has a file open: nothing changes at all.
	before := list()
	path, _ := windows.UTF16PtrFromString("locked")
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = do(t, u, `function main(a) { for (const f of a) write(f, "x"); write("new", "x") }`, "first", "locked")
	_ = windows.CloseHandle(h)
	if err == nil {
		t.Error("wrote a file that another program holds")
	}
	wantTree(t, list(), before)
}
