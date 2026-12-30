package cli

import (
	"os"
	"testing"
)

func TestBackgroundMergesNextToUntrackedFiles(t *testing.T) {
	bgSandbox(t, writes("sum.txt", "x"), answer("ok"))
	bgFlags.wait, bgFlags.yes = true, true
	if _, err := bg(bgStart, "task"); err != nil {
		t.Fatal(err)
	}
	put(t, "scratch.txt", "mine")
	if out, err := bg(bgMerge, onlyJob(t).ID); err != nil {
		t.Fatalf("%s, %v", out, err)
	}
	if b, _ := os.ReadFile("scratch.txt"); string(b) != "mine" {
		t.Errorf("the untracked file holds %q", b)
	}
	if _, err := os.Stat("sum.txt"); err != nil {
		t.Error(err)
	}
}

func TestBackgroundKeepsAnUntrackedFileTheMergeWouldReplace(t *testing.T) {
	bgSandbox(t, writes("sum.txt", "x"), answer("ok"))
	bgFlags.wait, bgFlags.yes = true, true
	if _, err := bg(bgStart, "task"); err != nil {
		t.Fatal(err)
	}
	put(t, "sum.txt", "mine")
	if _, err := bg(bgMerge, onlyJob(t).ID); err == nil {
		t.Error("merged over an untracked file")
	}
	if b, _ := os.ReadFile("sum.txt"); string(b) != "mine" {
		t.Errorf("the untracked file holds %q", b)
	}
}

func TestNamesFile(t *testing.T) {
	for _, c := range []struct {
		command, file string
		want          bool
	}{
		{"python test_calc.py", "calc.py", false},
		{"python calc.py", "calc.py", true},
		{"sh ./tests/run.sh -v", "tests/run.sh", true},
		{`python "calc.py"`, "calc.py", true},
		{"python calc.pyw", "calc.py", false},
	} {
		if got := namesFile(c.command, c.file); got != c.want {
			t.Errorf("namesFile(%q, %q) = %v", c.command, c.file, got)
		}
	}
}
