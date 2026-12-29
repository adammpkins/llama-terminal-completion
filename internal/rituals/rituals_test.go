package rituals

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPath(t *testing.T) {
	dir := t.TempDir()
	old := configDirFunc
	configDirFunc = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDirFunc = old })
	got, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "lt", "rituals.json")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestLoadMissingFile(t *testing.T) {
	all, err := Load(filepath.Join(t.TempDir(), "nope", "rituals.json"))
	if err != nil {
		t.Fatalf("Load error = %v, want none", err)
	}
	if len(all) != 0 {
		t.Errorf("Load = %v, want empty", all)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	path := filepath.Join(dir, "lt", "rituals.json")
	created := utc(2026, 12, 1, 9, 0)
	lastRun := utc(2026, 12, 28, 7, 30)
	r1 := Ritual{
		Name: "b-report", Prompt: "write the report", Schedule: "daily 07:30",
		Dir: work, Enabled: true, LastRun: lastRun, LastExit: 0, CreatedAt: created,
	}
	r2 := Ritual{
		Name: "a-sweep", Prompt: "sweep the decks", Schedule: "weekly mon 09:00",
		Dir: work, Write: true, Enabled: false, LastExit: 1, CreatedAt: created,
	}
	if err := Save(path, r1); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, r2); err != nil {
		t.Fatal(err)
	}
	all, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("Load returned %d rituals, want 2: %v", len(all), all)
	}
	if all[0] != r2 || all[1] != r1 {
		t.Errorf("Load = %v, want [%v %v] sorted by name", all, r2, r1)
	}
	// The store folder holds only the store file: no temp file left behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "rituals.json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("store dir entries = %v, want [rituals.json]", names)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("file mode = %o, want 600", perm)
		}
		di, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if perm := di.Mode().Perm(); perm != 0o700 {
			t.Errorf("dir mode = %o, want 700", perm)
		}
	}
}

func TestSaveValidation(t *testing.T) {
	work := t.TempDir()
	valid := Ritual{
		Name: "ok", Prompt: "p", Schedule: "daily 07:30",
		Dir: work, Enabled: true, CreatedAt: utc(2026, 12, 1, 9, 0),
	}
	bad := []struct {
		name string
		mut  func(*Ritual)
	}{
		{"uppercase name", func(r *Ritual) { r.Name = "Bad" }},
		{"empty name", func(r *Ritual) { r.Name = "" }},
		{"name too long", func(r *Ritual) { r.Name = strings.Repeat("a", 42) }},
		{"leading dash", func(r *Ritual) { r.Name = "-lead" }},
		{"slash in name", func(r *Ritual) { r.Name = "a/b" }},
		{"blank prompt", func(r *Ritual) { r.Prompt = "   " }},
		{"bad schedule", func(r *Ritual) { r.Schedule = "hourly" }},
		{"relative dir", func(r *Ritual) { r.Dir = "relative/path" }},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			r := valid
			c.mut(&r)
			path := filepath.Join(t.TempDir(), "rituals.json")
			if err := Save(path, r); err == nil {
				t.Fatalf("Save error = nil, want error (%s)", c.name)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("store file exists after failed Save, stat err = %v", err)
			}
		})
	}
	// Boundary names: one character and forty-one characters are accepted.
	for _, name := range []string{"a", strings.Repeat("a", 41)} {
		r := valid
		r.Name = name
		path := filepath.Join(t.TempDir(), "rituals.json")
		if err := Save(path, r); err != nil {
			t.Errorf("Save(%q) error = %v, want none", name, err)
		}
	}
}

func TestSaveReplacesByName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rituals.json")
	work := t.TempDir()
	base := Ritual{Prompt: "one", Schedule: "daily 07:30", Dir: work, Enabled: true, CreatedAt: utc(2026, 12, 1, 9, 0)}
	other := base
	other.Name = "keep"
	base.Name = "swap"
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, other); err != nil {
		t.Fatal(err)
	}
	base.Prompt = "two"
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	all, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("Load returned %d rituals, want 2: %v", len(all), all)
	}
	if all[0].Name != "keep" || all[1].Name != "swap" {
		t.Fatalf("names = [%s %s], want [keep swap]", all[0].Name, all[1].Name)
	}
	if all[1].Prompt != "two" {
		t.Errorf("replaced prompt = %q, want %q", all[1].Prompt, "two")
	}
}

func TestSaveFillsCreatedAtWhenZero(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 20, 30, 123456789, time.UTC)
	old := nowFunc
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = old })

	path := filepath.Join(t.TempDir(), "rituals.json")
	work := t.TempDir()
	r := Ritual{Name: "new", Prompt: "p", Schedule: "daily 07:30", Dir: work, Enabled: true}
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	all, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 29, 10, 20, 30, 0, time.UTC)
	if len(all) != 1 {
		t.Fatalf("Load returned %d rituals, want 1: %v", len(all), all)
	}
	if !all[0].CreatedAt.Equal(want) {
		t.Errorf("CreatedAt = %v, want %v", all[0].CreatedAt, want)
	}
	// An explicit CreatedAt is preserved.
	set := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	r2 := r
	r2.Name = "old"
	r2.CreatedAt = set
	if err := Save(path, r2); err != nil {
		t.Fatal(err)
	}
	all, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range all {
		if got.Name == "old" && !got.CreatedAt.Equal(set) {
			t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, set)
		}
	}
}

func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rituals.json")
	work := t.TempDir()
	mk := func(name, prompt string) Ritual {
		return Ritual{Name: name, Prompt: prompt, Schedule: "daily 07:30", Dir: work, Enabled: true, CreatedAt: utc(2026, 12, 1, 9, 0)}
	}
	if err := Save(path, mk("stay", "s")); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, mk("go", "g")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path, "go"); err != nil {
		t.Fatal(err)
	}
	all, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Name != "stay" || all[0].Prompt != "s" {
		t.Errorf("after Remove, Load = %v, want [stay]", all)
	}
	if err := Remove(path, "go"); err == nil {
		t.Error("Remove of missing ritual error = nil, want error")
	}
	if err := Remove(path, "Bad_Name"); err == nil {
		t.Error("Remove with invalid name error = nil, want error")
	}
	if err := Remove(filepath.Join(t.TempDir(), "absent.json"), "stay"); err == nil {
		t.Error("Remove on missing file error = nil, want error")
	}
}

func TestLoadNamesInvalidEntries(t *testing.T) {
	abs := t.TempDir()
	good := Ritual{Name: "good", Prompt: "p", Schedule: "daily 07:30", Dir: abs}
	bad := map[string]Ritual{
		"BadName":  {Name: "BadName", Prompt: "p", Schedule: "daily 07:30", Dir: abs},
		"badsched": {Name: "badsched", Prompt: "p", Schedule: "hourly", Dir: abs},
		"good":     good, // twice
	}
	for name, r := range bad {
		path := filepath.Join(t.TempDir(), "rituals.json")
		data, err := json.Marshal([]Ritual{good, r})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Load with a bad %s: error %v, want one that names it", name, err)
		}
		if err := Save(path, good); err == nil {
			t.Errorf("Save over a file with a bad %s: no error, the entry is lost", name)
		}
		if after, err := os.ReadFile(path); err != nil || string(after) != string(data) {
			t.Errorf("the file changed: %s, %v", after, err)
		}
	}
}

func TestLoadMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rituals.json")
	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("Load of malformed JSON error = nil, want error")
	}
}

func TestDue(t *testing.T) {
	now := utc(2026, 12, 29, 8, 0)
	mk := func(name, sched string, enabled bool, lastRun, createdAt time.Time) Ritual {
		return Ritual{Name: name, Schedule: sched, Enabled: enabled, LastRun: lastRun, CreatedAt: createdAt}
	}
	r1 := mk("r1", "daily 07:30", true, utc(2026, 12, 28, 7, 30), utc(2026, 12, 1, 9, 0))
	r2 := mk("r2", "daily 07:30", true, utc(2026, 12, 29, 7, 30), utc(2026, 12, 1, 9, 0))
	r3 := mk("r3", "daily 07:30", false, utc(2026, 12, 28, 7, 30), utc(2026, 12, 1, 9, 0))
	r4 := mk("r4", "every 30m", true, now.Add(-31*time.Minute), utc(2026, 12, 1, 9, 0))
	r5 := mk("r5", "every 30m", true, now.Add(-29*time.Minute), utc(2026, 12, 1, 9, 0))
	// Never run and a week overdue: due, but exactly once.
	r6 := mk("r6", "daily 07:30", true, time.Time{}, utc(2026, 12, 22, 9, 0))
	input := []Ritual{r2, r1, r3, r4, r5, r6}
	got := Due(input, now)
	want := []string{"r1", "r4", "r6"}
	if len(got) != len(want) {
		t.Fatalf("Due returned %d rituals, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Name != want[i] {
			t.Errorf("Due[%d] = %s, want %s (order must follow input)", i, got[i].Name, want[i])
		}
	}
	// Right at the scheduled moment it is due; one second later it is not.
	exact := mk("e", "daily 07:30", true, utc(2026, 12, 28, 7, 30), utc(2026, 12, 1, 9, 0))
	if got := Due([]Ritual{exact}, utc(2026, 12, 29, 7, 30)); len(got) != 1 {
		t.Errorf("Due at the exact slot = %v, want [e]", got)
	}
	if got := Due([]Ritual{exact}, time.Date(2026, 12, 29, 7, 29, 59, 0, time.UTC)); len(got) != 0 {
		t.Errorf("Due one second early = %v, want none", got)
	}
}

func TestDueReadsTheClockInTheLocalZone(t *testing.T) {
	zone := time.FixedZone("local", -5*3600)
	r := Ritual{Name: "r", Schedule: "daily 07:30", Enabled: true, CreatedAt: utc(2026, 12, 29, 3, 0)} // 22:00 the day before
	if got := Due([]Ritual{r}, time.Date(2026, 12, 29, 7, 29, 0, 0, zone)); len(got) != 0 {
		t.Errorf("due before 07:30 local time: %v", got)
	}
	if got := Due([]Ritual{r}, time.Date(2026, 12, 29, 7, 30, 0, 0, zone)); len(got) != 1 {
		t.Error("not due at 07:30 local time")
	}
}

func freezeNow(t *testing.T, at time.Time) {
	t.Helper()
	old := nowFunc
	nowFunc = func() time.Time { return at }
	t.Cleanup(func() { nowFunc = old })
}

func TestLockAcquireRelease(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rituals.json")
	lockPath := path + ".lock"
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	freezeNow(t, now)

	unlock, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatalf("Lock ok = %v, err = %v, want ok", ok, err)
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	held, err := time.Parse(time.RFC3339Nano, string(data))
	if err != nil {
		t.Fatalf("lock content %q is not RFC3339: %v", data, err)
	}
	if !held.Equal(now) {
		t.Errorf("lock holds %v, want %v", held, now)
	}
	if _, ok2, err2 := Lock(path); err2 != nil || ok2 {
		t.Errorf("second Lock ok = %v, err = %v, want blocked", ok2, err2)
	}
	unlock()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Errorf("lock file still present after unlock, stat err = %v", err)
	}
	unlock() // idempotent
	unlock2, ok3, err3 := Lock(path)
	if err3 != nil || !ok3 {
		t.Fatalf("re-Lock after unlock ok = %v, err = %v, want ok", ok3, err3)
	}
	unlock2()
}

func TestLockStaleTakeover(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	freezeNow(t, now)

	cases := []struct {
		name    string
		content string
		wantOK  bool
	}{
		{"fresh", now.Add(-time.Hour).UTC().Format(time.RFC3339Nano), false},
		{"exactly two hours", now.Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano), false},
		{"two hours plus a second", now.Add(-2*time.Hour - time.Second).UTC().Format(time.RFC3339Nano), true},
		{"three hours", now.Add(-3 * time.Hour).UTC().Format(time.RFC3339Nano), true},
		{"no time in it yet", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rituals.json")
			lockPath := path + ".lock"
			if err := os.WriteFile(lockPath, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(lockPath, now, now); err != nil {
				t.Fatal(err)
			}
			unlock, ok, err := Lock(path)
			if err != nil {
				t.Fatalf("Lock error = %v", err)
			}
			if ok != c.wantOK {
				t.Fatalf("Lock ok = %v, want %v", ok, c.wantOK)
			}
			if !ok {
				return
			}
			defer unlock()
			data, err := os.ReadFile(lockPath)
			if err != nil {
				t.Fatal(err)
			}
			held, err := time.Parse(time.RFC3339Nano, string(data))
			if err != nil {
				t.Fatal(err)
			}
			if !held.Equal(now) {
				t.Errorf("taken-over lock holds %v, want %v", held, now)
			}
		})
	}
}

func TestInstallCommandWindows(t *testing.T) {
	cmd, note, err := InstallCommand("windows", `C:\Program Files\LlamaTerm\lt.exe`, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := `schtasks /Create /F /SC MINUTE /MO 5 /TN "LlamaTerm rituals" /TR "conhost.exe --headless \"C:\Program Files\LlamaTerm\lt.exe\" ritual run-due"`
	if cmd != want {
		t.Errorf("command = %q,\nwant    %q", cmd, want)
	}
	wantNote := "registers the Windows task \"LlamaTerm rituals\", running every 5 minute(s); run it in the Command Prompt (cmd), PowerShell reads the quotes differently"
	if note != wantNote {
		t.Errorf("note = %q,\nwant   %q", note, wantNote)
	}
	// Without spaces no inner quotes are needed, so any shell will do, and goos matching is case-insensitive.
	cmd2, _, err := InstallCommand("Windows", `C:\lt.exe`, 59)
	if err != nil {
		t.Fatal(err)
	}
	want2 := `schtasks /Create /F /SC MINUTE /MO 59 /TN "LlamaTerm rituals" /TR "conhost.exe --headless C:\lt.exe ritual run-due"`
	if cmd2 != want2 {
		t.Errorf("command = %q,\nwant    %q", cmd2, want2)
	}
}

func TestInstallCommandUnix(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			cmd, note, err := InstallCommand(goos, "/usr/local/bin/lt", 15)
			if err != nil {
				t.Fatal(err)
			}
			line := `*/15 * * * * "/usr/local/bin/lt" ritual run-due`
			want := "(crontab -l 2>/dev/null | grep -v '\" ritual run-due$'; echo '" + line + "') | crontab -"
			if cmd != want {
				t.Errorf("command = %q,\nwant    %q", cmd, want)
			}
			wantNote := "installs this crontab line, replacing an earlier one of lt and keeping all others: " + line
			if note != wantNote {
				t.Errorf("note = %q,\nwant   %q", note, wantNote)
			}
		})
	}
}

func TestInstallCommandErrors(t *testing.T) {
	badIntervals := []int{0, 60, -1}
	for _, n := range badIntervals {
		if _, _, err := InstallCommand("windows", `C:\lt.exe`, n); err == nil {
			t.Errorf("InstallCommand interval %d: error = nil, want error", n)
		}
	}
	badExes := []string{
		`C:\bad"name.exe`,
		`C:\bad'name.exe`,
		`C:\bad%name.exe`,
		"C:\\line\nbreak.exe",
		"C:\\line\rbreak.exe",
	}
	for _, exe := range badExes {
		if _, _, err := InstallCommand("windows", exe, 5); err == nil {
			t.Errorf("InstallCommand exe %q: error = nil, want error", exe)
		}
		if _, _, err := InstallCommand("linux", exe, 5); err == nil {
			t.Errorf("InstallCommand exe %q (linux): error = nil, want error", exe)
		}
	}
	if _, _, err := InstallCommand("plan9", "/bin/lt", 5); err == nil {
		t.Error("InstallCommand(plan9): error = nil, want error")
	}
}

func TestUnlockLeavesALaterOwnerAlone(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "rituals.json")
	freezeNow(t, now)
	first, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	freezeNow(t, now.Add(3*time.Hour))
	second, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	first()
	if _, ok, _ := Lock(path); ok {
		t.Error("the first owner released the second one's lock")
	}
	second()
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestOnlyOneTakesOverAStaleLock(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	freezeNow(t, now)
	for range 50 {
		path := filepath.Join(t.TempDir(), "rituals.json")
		old := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
		if err := os.WriteFile(path+".lock", []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, ok, _ := Lock(path); ok {
					won.Add(1)
				}
			})
		}
		wg.Wait()
		// None is fine: Windows does not remove a file that another one reads.
		if won.Load() > 1 {
			t.Fatalf("%d hold the lock", won.Load())
		}
	}
}
