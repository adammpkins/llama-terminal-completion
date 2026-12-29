package jobs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "jobs"))
	if all, err := s.List(); err != nil || len(all) != 0 {
		t.Fatalf("an empty store lists %v, %v", all, err)
	}
	for _, id := range []string{"20261229-100000-aaaa", "20261229-110000-bbbb"} {
		if err := s.Save(&Job{ID: id, Task: "t " + id, State: Ready}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Save(&Job{ID: "../evil"}); err == nil {
		t.Error("an id with a path was saved")
	}
	all, err := s.List()
	if err != nil || len(all) != 2 || all[0].ID != "20261229-110000-bbbb" {
		t.Fatalf("List = %v, %v", all, err)
	}
	if j, err := s.Find("20261229-10"); err != nil || j.Task != "t 20261229-100000-aaaa" {
		t.Errorf("Find = %+v, %v", j, err)
	}
	for _, prefix := range []string{"", "2026", "nope"} {
		if _, err := s.Find(prefix); err == nil {
			t.Errorf("Find(%q) found one", prefix)
		}
	}
	if err := os.WriteFile(filepath.Join(s.dir, "20261229-120000-cccc.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if all, err := s.List(); err == nil || len(all) != 2 {
		t.Errorf("with a broken record List = %d jobs, %v", len(all), err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dir, ".*.tmp")); len(left) != 0 {
		t.Errorf("temporary files are left: %v", left)
	}
}

func TestLost(t *testing.T) {
	identityFunc = func(pid int) string { return map[int]string{7: "now"}[pid] }
	t.Cleanup(func() { identityFunc = Identity })
	s := Open(t.TempDir())
	for _, c := range []struct {
		name string
		job  Job
		want State
	}{
		{"its process runs", Job{PID: 7, Process: "now"}, Running},
		{"its number was given to another", Job{PID: 7, Process: "before"}, Lost},
		{"its process is gone", Job{PID: 8, Process: "x"}, Lost},
		{"its process is unknown", Job{PID: 8}, Lost},
		{"just started", Job{Started: time.Now()}, Running},
		{"never came up", Job{Started: time.Now().Add(-time.Hour)}, Lost},
	} {
		c.job.ID, c.job.State = NewID(), Running
		if err := s.Save(&c.job); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Find(c.job.ID); err != nil || got.State != c.want {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}

func TestIdentity(t *testing.T) {
	own := Identity(os.Getpid())
	if own == "" || own != Identity(os.Getpid()) {
		t.Errorf("own identity = %q", own)
	}
	cmd := exec.Command("go", "version")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if got := Identity(cmd.Process.Pid); got != "" && got == own {
		t.Errorf("an ended process has the identity %q", got)
	}
	if Identity(0) != "" || strings.TrimSpace(own) != own {
		t.Error("process 0 has an identity")
	}
}
