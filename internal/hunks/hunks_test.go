package hunks

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUnified(t *testing.T) {
	const old = "alpha\nbeta\ngamma\ndelta\nepsilon\nzeta\neta\ntheta\n"
	const new = "alpha\nBETA\ngamma\ndelta\nEPSILON\nzeta\neta\ntheta\niota\n"
	cases := []struct {
		name, old, new string
		context        int
		want           string
	}{
		{"three hunks", old, new, 1, "@@ -1,3 +1,3 @@\n alpha\n-beta\n+BETA\n gamma\n" +
			"@@ -4,3 +4,3 @@\n delta\n-epsilon\n+EPSILON\n zeta\n@@ -8,1 +8,2 @@\n theta\n+iota\n"},
		{"close changes share a hunk", "1\na\n2\nb\n3\n", "1\nA\n2\nB\n3\n", 1, "@@ -1,5 +1,5 @@\n 1\n-a\n+A\n 2\n-b\n+B\n 3\n"},
		{"start of a side without lines", "a\nb\n", "a\nx\nb\n", 0, "@@ -1,0 +2,1 @@\n+x\n"},
		{"into an empty file", "", "x\n", 3, "@@ -0,0 +1,1 @@\n+x\n"},
		{"only the ending", "a\r\nb\r\n", "a\nb\r\n", 0, "@@ -1,1 +1,1 @@\n-a\r\n+a\n"},
		{"final newline added", "a\nb", "a\nb\n", 1, "@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"},
		{"unchanged last line without newline", "a\nb", "A\nb", 1, "@@ -1,2 +1,2 @@\n-a\n+A\n b\n\\ No newline at end of file\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Unified("f.txt", Diff(c.old, c.new, c.context)); got != "--- a/f.txt\n+++ b/f.txt\n"+c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
	if hs := Diff(old, old, 3); hs != nil || Unified("f.txt", hs) != "" {
		t.Errorf("equal texts gave %v", hs)
	}
}

func TestApplyMixed(t *testing.T) {
	const old = "one\r\ntwo\nthree\nfour\nfive"
	const new = "ONE\r\ntwo\nthree\nfour\nfive\nsix"
	hs := Diff(old, new, 1)
	if len(hs) != 2 {
		t.Fatalf("%d hunks, want 2", len(hs))
	}
	for _, c := range []struct {
		accept []bool
		want   string
	}{
		{[]bool{true, false}, "ONE\r\ntwo\nthree\nfour\nfive"},
		{[]bool{false, true}, "one\r\ntwo\nthree\nfour\nfive\nsix"},
	} {
		if got, err := Apply(old, new, hs, c.accept); err != nil || got != c.want {
			t.Errorf("Apply(%v) = %q, %v; want %q", c.accept, got, err, c.want)
		}
	}
}

func TestApplyRefusesForeignHunks(t *testing.T) {
	const old, new = "a\nb\nc\n", "a\nB\nc\nD\n"
	hs := Diff(old, new, 0)
	yes := []bool{true, true}
	for name, try := range map[string]func() (string, error){
		"too few decisions": func() (string, error) { return Apply(old, new, hs, yes[:1]) },
		"a missing hunk":    func() (string, error) { return Apply(old, new, hs[:1], yes[:1]) },
		"wrong order":       func() (string, error) { return Apply(old, new, []Hunk{hs[1], hs[0]}, yes) },
		"another old text":  func() (string, error) { return Apply("a\nX\nc\n", new, hs, yes) },
		"another new text":  func() (string, error) { return Apply(old, "a\nB\nc\nE\n", hs, yes) },
		"another ending":    func() (string, error) { return Apply("a\nb\r\nc\n", new, hs, yes) },
		"beyond the end":    func() (string, error) { return Apply("a\n", new, hs, yes) },
		"negative start":    func() (string, error) { return Apply(old, new, []Hunk{{OldStart: -1}, hs[1]}, yes) },
	} {
		if got, err := try(); err == nil {
			t.Errorf("%s: no error, got %q", name, got)
		}
	}
}

// randomPair returns a text and an edited copy of it, with few distinct lines
// so that there are many ways to match them.
func randomPair(r *rand.Rand) (string, string) {
	line := func() string {
		return []string{"a", "b", "c", "", "{"}[r.Intn(5)] + []string{"\n", "\n", "\n", "\r\n"}[r.Intn(4)]
	}
	var o, n []string
	for range r.Intn(25) {
		l := line()
		if r.Intn(6) > 0 {
			o = append(o, l)
		}
		if r.Intn(6) > 0 {
			n = append(n, l)
		} else if r.Intn(2) > 0 {
			n = append(n, line())
		}
	}
	old, new := strings.Join(o, ""), strings.Join(n, "")
	if r.Intn(4) == 0 {
		old = strings.TrimSuffix(old, "\n")
	}
	if r.Intn(4) == 0 {
		new = strings.TrimSuffix(new, "\n")
	}
	return old, new
}

// distance is the smallest number of added and removed lines, the slow way.
func distance(o, n []string) int {
	row := make([]int, len(n)+1)
	for j := range row {
		row[j] = j
	}
	for i := range o {
		diag := row[0]
		row[0]++
		for j := range n {
			up := row[j+1]
			if o[i] == n[j] {
				row[j+1] = diag
			} else {
				row[j+1] = min(up, row[j]) + 1
			}
			diag = up
		}
	}
	return row[len(n)]
}

func TestRandomPairs(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := range 3000 {
		old, new := randomPair(r)
		hs := Diff(old, new, i%4)
		edits := 0
		for _, h := range hs {
			for _, l := range h.Lines {
				if l.Op != ' ' {
					edits++
				}
			}
		}
		if want := distance(splitLines(old), splitLines(new)); edits != want {
			t.Fatalf("%q -> %q: %d edits, %d are enough", old, new, edits, want)
		}
		accept := make([]bool, len(hs))
		if got, err := Apply(old, new, hs, accept); err != nil || got != old {
			t.Fatalf("%q -> %q: none accepted gave %q, %v", old, new, got, err)
		}
		for j := range accept {
			accept[j] = true
		}
		if got, err := Apply(old, new, hs, accept); err != nil || got != new {
			t.Fatalf("%q -> %q: all accepted gave %q, %v", old, new, got, err)
		}
		// Accepting some and then the rest leads to the new text too.
		for j := range accept {
			accept[j] = r.Intn(2) == 0
		}
		half, err := Apply(old, new, hs, accept)
		if err != nil {
			t.Fatal(err)
		}
		rest := Diff(half, new, i%4)
		if got, err := Apply(half, new, rest, slices.Repeat([]bool{true}, len(rest))); err != nil || got != new {
			t.Fatalf("%q -> %q via %q gave %q, %v", old, new, half, got, err)
		}
	}
}

func TestGitAcceptsThePatches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	r := rand.New(rand.NewSource(2))
	type want struct{ name, text string }
	var files []want
	var patch strings.Builder
	for i := 0; len(files) < 200; i++ {
		old, new := randomPair(r)
		if old == new || old == "" || new == "" {
			continue // git wants its own headers for new and deleted files
		}
		name := fmt.Sprintf("f%d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, want{name, new})
		patch.WriteString(Unified(name, Diff(old, new, 3)))
	}
	if err := os.WriteFile(filepath.Join(dir, "all.patch"), []byte(patch.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-c", "core.autocrlf=false", "apply", "--whitespace=nowarn", "all.patch")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s", err, out)
	}
	for _, f := range files {
		got, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil || string(got) != f.text {
			t.Errorf("%s = %q, %v; want %q", f.name, got, err, f.text)
		}
	}
}

func TestBigFiles(t *testing.T) {
	lines := make([]string, 20000)
	other := make([]string, len(lines))
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d\n", i)
		other[i] = fmt.Sprintf("other %d\n", i)
	}
	old := strings.Join(lines, "")
	start := time.Now()
	if hs := Diff(old, strings.Join(other, ""), 3); len(hs) != 1 || hs[0].OldLines != len(lines) || hs[0].NewLines != len(lines) {
		t.Errorf("different files: %d hunks", len(hs))
	}
	edited := slices.Clone(lines)
	edited[1], edited[10000], edited[19998] = "x\n", "y\n", "z\n"
	if hs := Diff(old, strings.Join(edited, ""), 3); len(hs) != 3 {
		t.Errorf("three edits far apart gave %d hunks", len(hs))
	}
	if took := time.Since(start); took > slowdown*2*time.Second {
		t.Errorf("took %v", took)
	}
}
