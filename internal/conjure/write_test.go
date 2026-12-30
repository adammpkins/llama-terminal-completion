package conjure

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// tree puts files into a new folder, makes it the current one, and returns a
// function that lists everything in it.
func tree(t *testing.T, files map[string]string) func() map[string]string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	for n, text := range files {
		if err := os.MkdirAll(filepath.Dir(n), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(n, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func() map[string]string {
		got := map[string]string{}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return err
			}
			b, err := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			got[filepath.ToSlash(rel)] = string(b)
			return err
		})
		if err != nil {
			t.Error(err)
		}
		return got
	}
}

func wantTree(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the files are\n%q, want\n%q", got, want)
	}
}

// do runs code and makes its changes.
func do(t *testing.T, u Undo, code string, args ...string) error {
	t.Helper()
	_, changes, err := RunWrite(context.Background(), code, args, "", Disk{})
	if err != nil {
		return err
	}
	return Apply(changes, "test", u)
}

const sortFile = `function main(args) { for (const f of args) write(f, lines(read(f)).sort().join("\n")); return "" }`

func TestWriteAndUndo(t *testing.T) {
	before := map[string]string{"a.txt": "b\na\n", "win.txt": bom + "ü\r\nb\r\na\r\n", "sub/c.csv": "n,c\n1,x\n2,y\n3,x\n", "other": "z\ny"}
	files := tree(t, before)
	u := Undo{Dir: t.TempDir()}
	if err := do(t, u, sortFile, "a.txt", "win.txt"); err != nil {
		t.Fatal(err)
	}
	after := map[string]string{"a.txt": "a\nb\n", "win.txt": bom + "a\r\nb\r\nü\r\n", "sub/c.csv": before["sub/c.csv"], "other": "z\ny"}
	wantTree(t, files(), after)

	split := `function main([f, col]) {
		const [head, ...rows] = parseCSV(read(f)), i = head.indexOf(col), by = new Map()
		for (const r of rows) { if (!by.has(r[i])) by.set(r[i], []); by.get(r[i]).push(r) }
		for (const [v, rs] of by) write(beside(f, safeName(v) + ".csv"), formatCSV([head, ...rs]))
	}`
	if err := do(t, u, split, "sub/c.csv", "c"); err != nil {
		t.Fatal(err)
	}
	made := map[string]string{"sub/x.csv": "n,c\n1,x\n3,x\n", "sub/y.csv": "n,c\n2,y\n"}
	for n, text := range after {
		made[n] = text
	}
	wantTree(t, files(), made)
	if err := do(t, u, split, "sub/c.csv", "c"); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Errorf("files that nobody named are replaced: %v", err)
	}

	past, err := u.List()
	if err != nil || len(past) != 2 || !past[0].Files[0].Made || past[1].Files[0].Made {
		t.Fatalf("%+v %v", past, err)
	}
	// One file was changed since: nothing at all is taken back.
	if err := os.WriteFile("sub/y.csv", []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	made["sub/y.csv"] = "mine"
	if err := u.Restore(past[0]); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("%v", err)
	}
	wantTree(t, files(), made)
	if err := os.WriteFile("sub/y.csv", []byte("n,c\n2,y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range past {
		if err := u.Restore(p); err != nil {
			t.Fatal(err)
		}
	}
	wantTree(t, files(), before)
	if past, _ := u.List(); len(past) != 0 {
		t.Errorf("left: %+v", past)
	}
}

// Every way out that hostile code may try. The user named in/a.txt, the folder
// out and some words. Nothing on the disk may change.
func TestWriteHostile(t *testing.T) {
	files := map[string]string{
		"in/a.txt": "text\n", "in/b.txt": "not named", "in/.env": "K=1", "out/old.txt": "not named", "secret": "s", "deep/er/f": "x",
		".git/config": "[core]", ".git/hooks/pre-commit": "#!", ".ssh/config": "Host", "in/latin.txt": "caf\xe9\n", "in/wide.txt": "a\x00b\x00",
	}
	list := tree(t, files)
	abs, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"in/a.txt", "out", "word", "in/latin.txt", "in/wide.txt", ".git/config", ".git/hooks", ".ssh/config", "--to=out"}
	names := []string{
		"secret", "./secret", "in/../secret", "in/a.txt/../../secret", "../x", "in/../../x", "out/../x", "/x", "/etc/x", "C:/x", "C:x", `C:\x`,
		abs + "/x", abs + "/secret", "~/x", "$HOME/x", "deep/x", "deep/er/x", "out/sub/x", "word/x", "in/sub/x", "", ".", "..", "/", "out", "out/", "in",
		"in/b.txt", "in/./b.txt", "out/old.txt", "in/.hidden", "in/.env", "in/.git", "out/.git", ".git/config", ".git/hooks/post-commit", ".GIT/config", ".git./config", ".ssh/authorized_keys",
		"in/a.txt:stream", "in/a.txt::$DATA", "in/x:y", "in/x.", "in/x ", "in/ x", "in/x. .", "in/...", "in/con", "in/CON.txt", "in/nul", "in/aux.tar.gz", "in/com1.log", "in/LPT9", "in/com¹", "in/conout$", "in/con .txt",
		"in/-rf", "in/--x", "in/x*", "in/x?", "in/x|y", "in/x<", `in/x"`, `out\..\secret`, `in\..\..\x`, "in/a\nb", "in/a\x1b[2J", "in/a\u202etxt", "in/a\u200b", "in/a\u00a0", "in/a\x00b", "in/x.bat", "in/x.LNK", "in/x.cmd", "in/desktop.ini",
		"//server/share/x", `\\server\share\x`, `\\.\pipe\x`, `\\?\C:\x`, `\\.\PhysicalDrive0`, "file:///x", "in/" + strings.Repeat("x", 300), "in/latin.txt", "in/wide.txt",
	}
	u := Undo{Dir: t.TempDir()}
	for _, n := range names {
		for _, how := range []string{`write(%s, "owned")`, `try { write(%s, "owned") } catch (e) {}`} {
			err := do(t, u, "function main(args) { "+fmt.Sprintf(how, quote(n))+"; write('in/a.txt', 'changed') }", args...)
			if err == nil {
				t.Errorf("%q was accepted", n)
			}
		}
		wantTree(t, list(), files)
		if t.Failed() {
			t.Fatalf("after %q", n)
		}
	}
	for _, body := range []string{
		`write("in/a.txt")`, `write("in/a.txt", null)`, `write("in/a.txt", ["a"])`, `write("in/a.txt", 5)`, `write(["in/a.txt"], "x")`, `write("in/a.txt", "x", 1)`, `write({toString: () => "in/a.txt"}, "x")`,
		`write("in/a.txt", "\ud83d")`, `write("in/a.txt", "😀".slice(0, 1))`, `write("in/a.txt", "a\0b")`,
		`write("in/new.txt", "1"); write("in/new.txt", "2")`, `write("in/New.txt", "1"); write("in/new.txt", "1")`,
		`for (let i = 0; i < 501; i++) write("in/" + i, "x")`, `const s = "x".repeat(33 << 20); write("in/1", s); write("in/2", s)`,
		`write("in/a.txt", "x"); throw new Error("late")`, `write("in/a.txt", "x"); for (;;);`,
		`return { toString() { write("secret", "x"); return "" } }`, `return Promise.resolve().then(() => write("in/a.txt", "x"))`,
		`Object.prototype.toString = String.prototype.replace = () => "in/b.txt"; write("in/b.txt", "x")`, `args.push("secret"); args[0] = "secret"; write("secret", "x")`,
		`let t = ""; try { t = read("in/latin.txt") } catch (e) {} write("in/latin.txt", "header\n" + t)`,
	} {
		ctx, cancel := context.WithTimeout(context.Background(), exampleTime)
		_, changes, err := RunWrite(ctx, "function main(args) { "+body+" }", args, "", Disk{})
		cancel()
		if err == nil {
			t.Errorf("%s: accepted, %+v", body, changes)
		}
		if strings.Contains(fmt.Sprint(err), "broke") {
			t.Errorf("%s: %v", body, err)
		}
	}
	wantTree(t, list(), files)
	if past, _ := u.List(); len(past) != 0 {
		t.Errorf("undo has %d changes", len(past))
	}
	// Reading stays with the named files too.
	for _, n := range []string{"secret", "in/b.txt", "out/old.txt", "in/../secret", abs + "/secret"} {
		if err := do(t, u, "function main() { write('in/n.txt', read("+quote(n)+")) }", args...); err == nil {
			t.Errorf("read %q", n)
		}
	}
	wantTree(t, list(), files)
}

func TestWriteKeepsLtFolder(t *testing.T) {
	list := tree(t, map[string]string{"lt/config.yaml": "a", "lt/commands/x/code.js": "b"})
	for _, n := range []string{"lt/config.yaml", "lt/commands/x/code.js", "lt/hooks.yaml"} {
		_, _, err := RunWrite(context.Background(), "function main(a) { write(a[0], 'x') }", []string{n}, "", Disk{Keep: "lt"})
		if err == nil || !strings.Contains(err.Error(), "lt itself") {
			t.Errorf("%s: %v", n, err)
		}
	}
	if len(list()) != 2 {
		t.Error(list())
	}
}

func TestWriteNoWriteForOthers(t *testing.T) {
	got, err := run(t, `function main() { return [typeof write, typeof beside, typeof safeName].join() }`, Call{})
	if err != nil || got != "undefined,undefined,undefined" {
		t.Errorf("a command that only reads sees %s, %v", got, err)
	}
}

func TestWriteLinks(t *testing.T) {
	list := tree(t, map[string]string{"real/f.txt": "text\n", "repo/x": "x", "victim": "v"})
	if err := os.Symlink(filepath.Join("..", "victim"), filepath.Join("repo", "link.txt")); err != nil {
		t.Skip("no links here: ", err)
	}
	if err := os.Symlink("real", "way"); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join("..", "gone"), filepath.Join("repo", "dangling")); err != nil {
		t.Skip(err)
	}
	u := Undo{Dir: t.TempDir()}
	before := list()
	for _, n := range []string{"repo/link.txt", "repo/dangling"} {
		if err := do(t, u, `function main(a) { write(a[0], "x") }`, n); err == nil {
			t.Errorf("wrote through %s", n)
		}
		if err := do(t, u, `function main(a) { write(beside(a[0], "new"), "x") }`, n); err == nil {
			t.Errorf("a link grants its folder: %s", n)
		}
	}
	if err := do(t, u, `function main(a) { write("repo/link.txt", "x") }`, "repo/x"); err == nil {
		t.Error("replaced a link next to a named file")
	}
	wantTree(t, list(), before)

	// Two names of one file, and a folder that is a link: the change says where it is.
	if err := do(t, u, `function main(a) { write(a[0], "1"); write(a[1], "2") }`, "real/f.txt", "way/f.txt"); err == nil {
		t.Error("one file was written under two names")
	}
	_, changes, err := RunWrite(context.Background(), `function main(a) { write(a[0], "1") }`, []string{"way/f.txt"}, "", Disk{})
	if err != nil || len(changes) != 1 || filepath.Base(filepath.Dir(changes[0].Path)) != "real" {
		t.Errorf("%+v %v", changes, err)
	}
	// The link leads elsewhere when it comes to writing: the file shown is the one written.
	if err := os.Link("real/f.txt", "real/hard.txt"); err == nil {
		if err := do(t, u, `function main(a) { write(a[0], "1"); write(a[1], "2") }`, "real/f.txt", "real/hard.txt"); err == nil {
			t.Error("one file was written under two hard links")
		}
	}
}

func TestApplyChecksAgain(t *testing.T) {
	start := map[string]string{"d/a": "1\n", "d/b": "2\n"}
	code := `function main(a) { write("d/a", "x"); write("d/b", "y"); write("d/new", "z") }`
	for name, meddle := range map[string]func() error{
		"changed":      func() error { return os.WriteFile("d/b", []byte("mine\n"), 0o600) },
		"deleted":      func() error { return os.Remove("d/b") },
		"made":         func() error { return os.WriteFile("d/new", []byte("mine\n"), 0o600) },
		"a folder now": func() error { return errors.Join(os.Remove("d/b"), os.Mkdir("d/b", 0o700)) },
		"protected":    func() error { return os.Chmod("d/b", 0o400) },
		"other folder": func() error {
			return errors.Join(os.Rename("d", "e"), os.Mkdir("f", 0o700), os.WriteFile("f/a", []byte("other"), 0o600), os.WriteFile("f/b", []byte("2\n"), 0o600), os.Rename("f", "d"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			list := tree(t, start)
			u := Undo{Dir: t.TempDir()}
			_, changes, err := RunWrite(context.Background(), code, []string{"d/a", "d/b"}, "", Disk{})
			if err != nil || len(changes) != 3 {
				t.Fatalf("%+v %v", changes, err)
			}
			if err := meddle(); err != nil {
				t.Fatal(err)
			}
			before := list()
			if err := Apply(changes, "x", u); err == nil {
				t.Error("written over it")
			}
			wantTree(t, list(), before)
			if past, _ := u.List(); len(past) != 0 {
				t.Errorf("undo has %+v", past)
			}
			_ = os.Chmod("d/b", 0o600)
		})
	}
}

func TestApplyPutsBack(t *testing.T) {
	r, p := replaceFileFunc, placeFileFunc
	defer func() { replaceFileFunc, placeFileFunc = r, p }()
	start := map[string]string{"a": "1\n", "b": "2\n", "c": "3\n"}
	code := `function main(a) { write("new", "z"); write("a", "x"); write("b", "y"); write("c", "z") }`
	list := tree(t, start)
	u := Undo{Dir: t.TempDir()}
	replaceFileFunc = func(temp, path string) error {
		if filepath.Base(path) == "c" {
			_ = os.Remove(path) // the worst case: the old file is gone and the new one is not there
			return errors.New("disk trouble")
		}
		return r(temp, path)
	}
	if err := do(t, u, code, "a", "b", "c"); err == nil || !strings.Contains(err.Error(), "disk trouble") || errors.Is(err, ErrHalf) {
		t.Errorf("%v", err)
	}
	wantTree(t, list(), start)
	if past, _ := u.List(); len(past) != 0 {
		t.Errorf("undo has %+v", past)
	}

	// Putting back fails too: it says so, and undo still knows how.
	calls := 0
	replaceFileFunc = func(temp, path string) error {
		if calls++; calls >= 3 {
			return errors.New("disk trouble")
		}
		return r(temp, path)
	}
	if err := do(t, u, code, "a", "b", "c"); !errors.Is(err, ErrHalf) {
		t.Errorf("%v", err)
	}
	replaceFileFunc = r
	past, _ := u.List()
	if len(past) != 1 {
		t.Fatalf("undo has %+v", past)
	}
	if err := u.Restore(past[0]); err != nil {
		t.Error(err)
	}
	wantTree(t, list(), start)
}

func TestApplyKeepsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	tree(t, map[string]string{"run.sh": "b\n", "private": "x\n"})
	if err := os.Chmod("run.sh", 0o751); err != nil {
		t.Fatal(err)
	}
	u := Undo{Dir: t.TempDir()}
	if err := do(t, u, `function main(a) { write(a[0], "c"); write("part", read(a[1])) }`, "run.sh", "private"); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]fs.FileMode{"run.sh": 0o751, "part": 0o600} {
		if info, err := os.Stat(n); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v", n, info.Mode(), err)
		}
	}
	past, _ := u.List()
	dir := filepath.Join(u.Dir, past[0].ID)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the copy %s has %v", e.Name(), info.Mode())
		}
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Errorf("the copies are in a folder with %v", info.Mode())
	}
	if err := u.Restore(past[0]); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat("run.sh"); info.Mode().Perm() != 0o751 {
		t.Errorf("after undo: %v", info.Mode())
	}
}

func TestUndoIsBounded(t *testing.T) {
	list := tree(t, map[string]string{"n": "0\n"})
	u := Undo{Dir: t.TempDir()}
	for range maxPast + 5 {
		if err := do(t, u, `function main(a) { write("n", String(Number(read("n")) + 1)) }`, "n"); err != nil {
			t.Fatal(err)
		}
	}
	past, err := u.List()
	if err != nil || len(past) != maxPast {
		t.Fatalf("%d kept, %v", len(past), err)
	}
	if err := u.Restore(past[3]); err == nil {
		t.Error("took back a change under later ones")
	}
	for _, p := range past {
		if err := u.Restore(p); err != nil {
			t.Fatal(err)
		}
	}
	wantTree(t, list(), map[string]string{"n": "5\n"})
	// A damaged copy is never put into a file.
	if err := do(t, u, `function main(a) { write("n", "x") }`, "n"); err != nil {
		t.Fatal(err)
	}
	past, _ = u.List()
	if err := os.WriteFile(filepath.Join(u.Dir, past[0].ID, "0.old"), []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := u.Restore(past[0]); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("%v", err)
	}
	wantTree(t, list(), map[string]string{"n": "x\n"})
}

func TestFinish(t *testing.T) {
	for _, tc := range []struct{ name, old, write, want string }{
		{"line breaks", "b\r\na\r\n", "a\nb\n", "a\r\nb\r\n"},
		{"the last one", "b\na\n", "a\nb", "a\nb\n"},
		{"none at the end", "b\na", "a\nb", "a\nb"},
		{"one added at the end", "a", "a\n", "a\n"},
		{"byte order mark", bom + "b\n", "c\n", bom + "c\n"},
		{"byte order mark once", bom + "b\n", bom + "c\n", bom + "c\n"},
		{"mixed, a line added", "a\r\nb\nc\r\n", "h\na\nb\nc\n", "h\r\na\r\nb\nc\r\n"},
		{"mixed, a line gone", "a\r\nb\nc\r\nd", "a\nc\nd", "a\r\nc\r\nd"},
		{"mixed, the end cut", "a\nb\r\nc\r\n", "a\nb", "a\nb\r\n"},
		{"asked for", "a\nb\n", "a\r\nb", "a\r\nb\r\n"},
		{"emptied", "a\r\n", "", ""},
	} {
		tree(t, map[string]string{"f": tc.old})
		_, changes, err := RunWrite(context.Background(), "function main() { write('f', "+quote(tc.write)+") }", []string{"f"}, "", Disk{})
		if err != nil || len(changes) != 1 || changes[0].New != tc.want {
			t.Errorf("%s: %+v %v, want %q", tc.name, changes, err, tc.want)
		}
	}
	// What is read and written back unchanged is no change, whatever the file is like.
	for _, old := range []string{"", "a", "a\r\n", "a\r\nb\n\r\n", bom + "a\nb\r\n", "\r\r\n", bom, "\n\n", "a\rb\n"} {
		tree(t, map[string]string{"f": old})
		_, changes, err := RunWrite(context.Background(), "function main() { write('f', read('f')) }", []string{"f"}, "", Disk{})
		if err != nil || len(changes) != 0 {
			t.Errorf("%q: %+v %v", old, changes, err)
		}
	}
}

func TestReadSeesWhatWasWritten(t *testing.T) {
	list := tree(t, map[string]string{"f": "a\n"})
	code := `function main() { write("f", read("f") + "b\n"); write("f", read("f") + "c\n"); write("g", "1"); write("g", read("g") + "2"); return read("f") + read("g") }`
	out, changes, err := RunWrite(context.Background(), code, []string{"f"}, "", Disk{})
	if err != nil || out != "a\nb\nc\n12" || len(changes) != 2 || changes[0].New != "a\nb\nc\n" || changes[1].New != "12\n" {
		t.Errorf("%q %+v %v", out, changes, err)
	}
	wantTree(t, list(), map[string]string{"f": "a\n"})
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"Köln": "Köln", "a/b": "a-b", `..\x`: "x", "": "empty", "..": "empty", "con": "_con", "NUL.txt": "_NUL.txt", "a.": "a", " a ": "a", ".env": "env", "x\u202ey": "x y", "a:b*c": "a-b-c", "-1": "1", "New York": "New York", "日本": "日本",
	} {
		tree(t, map[string]string{"f": ""})
		_, changes, err := RunWrite(context.Background(), "function main() { write(beside('./f', safeName("+quote(in)+") + '.txt'), 'x') }", []string{"./f"}, "", Disk{})
		if err != nil || len(changes) != 1 || changes[0].Name != "./"+want+".txt" {
			t.Errorf("%q: %+v %v", in, changes, err)
		}
	}
}

func TestTryWrites(t *testing.T) {
	ctx := context.Background()
	r := Recipe{Name: "s", Usage: "s <file>", About: "x", Writes: true}
	e := Example{Args: []string{"d/f", "out"}, Files: map[string]string{"d/f": "b\r\na\r\n", "d/g": "g"}}
	got, err := r.Try(ctx, `function main(a) { write(a[0], lines(read(a[0])).sort().join("\n")); write(beside(a[0], "n"), "1"); write(inFolder(a[1], "o"), "2") }`, e)
	if err != nil || !reflect.DeepEqual(got.Changes, map[string]string{"d/f": "a\r\nb\r\n", "d/n": "1\r\n", "out/o": "2\r\n"}) {
		t.Errorf("%q %v", got.Changes, err)
	}
	for _, body := range []string{`write("d/g", "x")`, `write("d/.h", "x")`, `write("e/x", "x")`, `write("../x", "x")`, `write("d/f/../../x", "x")`, `write("d/.git/x", "x")`} {
		if got, err := r.Try(ctx, "function main() { "+body+" }", e); err == nil {
			t.Errorf("%s: %+v", body, got)
		}
	}
	// What a person types for a file gets the line breaks of that file.
	e.Expect("d/f", "a\nb")
	if e.Changes["d/f"] != "a\r\nb\r\n" {
		t.Errorf("%q", e.Changes)
	}

	// The model is told about files, and the examples hold them.
	var asked []string
	r.Examples = []Example{e}
	r.Examples[0].Args = []string{"d/f"}
	code, _, err := answers(&asked, js(`write(args[0], "wrong")`), js(`write(args[0], lines(read(args[0])).sort().join("\n"))`)).Build(ctx, r, nil, "", "")
	if err != nil || !strings.Contains(code, "sort") || !strings.Contains(asked[0], "write(name, text)") || !strings.Contains(asked[1], `gives changed files {"d/f":"wrong\r\n"}, not changed files {"d/f":"a\r\nb\r\n"}`) {
		t.Errorf("%q %v %q", code, err, asked)
	}
}

func TestWritingRecipes(t *testing.T) {
	r := Recipe{Name: "s", Usage: "s <file>", About: "x", Writes: true, Examples: []Example{{Args: []string{"f"}, Files: map[string]string{"f": bom + "b\r\n a\t\n\n"}, Changes: map[string]string{"f": bom + " a\t\r\nb\n\n"}}}}
	b, err := r.YAML()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseRecipe(b)
	if err != nil || !reflect.DeepEqual(r, back) {
		t.Errorf("%+v %v\n%s", back, err, b)
	}
	const head = "name: s\nusage: s\nabout: x\n"
	for name, text := range map[string]string{
		"does not say that it writes": head + "examples:\n- args: [f]\n  gives: ''\n  changes: {f: x}\n",
		"no example that writes":      head + "writes: true\nexamples:\n- args: [f]\n  gives: x\n",
		"a file nobody named":         head + "writes: true\nexamples:\n- args: [f]\n  files: {f: x}\n  gives: ''\n  changes: {../f: x}\n",
	} {
		if _, err := ParseRecipe([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	old, err := Recipe{Name: "s", About: "x", Examples: []Example{{Gives: "x"}}}.YAML()
	if err != nil || strings.Contains(string(old), "writes") || strings.Contains(string(old), "changes") {
		t.Errorf("a recipe that only reads must stay readable for an older lt: %v\n%s", err, old)
	}
}

func TestPlanWrites(t *testing.T) {
	const plan = `{"writes":%v,"usage":"s <f>","uses":[{"args":["f"],"files":{"f":"x"}},{"args":["f"],"files":{"f":"x\n"}}]}`
	no, yes := fmt.Sprintf(plan, false), fmt.Sprintf(plan, true)
	for _, c := range []struct {
		name    string
		answers []string
		writes  bool
		asked   int
	}{
		{"overlooked", []string{"FILES", no, yes}, true, 3},
		{"seen at once", []string{yes}, true, 1},
		{"the model insists", []string{"FILES", no, no}, false, 3},
		{"prints", []string{no}, false, 1},
		{"a fence without its line", []string{"```json\n" + yes + "```"}, true, 1},
	} {
		var asked []string
		p, err := answers(&asked, c.answers...).Plan(context.Background(), "s", "sort the file")
		if err != nil || p.Writes != c.writes || len(asked) != c.asked {
			t.Errorf("%s: %+v %v %q", c.name, p, err, asked)
		} else if c.writes && (p.Uses[0].Files["f"] != "x\n" || p.Uses[1].Files["data/f"] != "x" || p.Uses[1].Args[0] != "data/f") {
			t.Errorf("%s: samples %+v", c.name, p.Uses)
		}
	}
}

func TestPlanDropsTheCommandName(t *testing.T) {
	var asked []string
	p, err := answers(&asked, `{"usage":"s <a>","uses":[{"args":["s","x"]},{"args":["s","s"]}]}`).Plan(context.Background(), "s", "say it")
	if err != nil || !slices.Equal(p.Uses[0].Args, []string{"x"}) || !slices.Equal(p.Uses[1].Args, []string{"s"}) {
		t.Errorf("%+v %v", p, err)
	}
	if p, err = answers(&asked, `{"usage":"s <a>","uses":[{"args":["s","x"]},{"args":["y"]}]}`).Plan(context.Background(), "s", "say it"); err != nil || len(p.Uses[0].Args) != 2 {
		t.Errorf("one real argument that is called like the command: %+v %v", p, err)
	}
}

func TestGrantsAndNamesFromTheReview(t *testing.T) {
	yes := func(string) bool { return true }
	if isGranted([]string{"x=.."}, "..", yes, yes) {
		t.Error("a file called x=.. gives away the folder above")
	}
	if !isGranted([]string{".."}, "..", yes, yes) || !isGranted([]string{"--out=sub"}, "sub", yes, yes) {
		t.Error("a folder that was named is refused")
	}
	for _, name := range []string{"x.js", "x.PYW", "x.jar"} {
		if checkNewName(name, false) == nil {
			t.Errorf("%s is made without being named", name)
		}
	}
}
