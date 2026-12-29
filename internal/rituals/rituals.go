// Package rituals stores recurring prompts (rituals) as a single JSON file
// in the user's config directory (<config>/lt/rituals.json). There is no
// daemon: the operating system calls "lt ritual run-due" on a short interval
// and this package decides which rituals are due at that moment.
package rituals

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// configDirFunc and nowFunc are seams so tests can point the store at a
// temporary directory and freeze time.
var (
	configDirFunc = os.UserConfigDir
	nowFunc       = time.Now
)

// nameRe is the only shape a ritual name may take; it keeps Load and Remove
// from ever joining a path onto the store location.
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// lockStaleAfter is how old a lock file may be before another run-due takes
// it over.
const lockStaleAfter = 2 * time.Hour

// Ritual is one recurring prompt: what to run, when, and where.
type Ritual struct {
	Name      string    `json:"name"` // ^[a-z0-9][a-z0-9-]{0,40}$
	Prompt    string    `json:"prompt"`
	Schedule  string    `json:"schedule"`
	Dir       string    `json:"dir"`   // absolute working folder
	Write     bool      `json:"write"` // may change files; default read-only
	Enabled   bool      `json:"enabled"`
	LastRun   time.Time `json:"last_run"`
	LastExit  int       `json:"last_exit"`
	CreatedAt time.Time `json:"created_at"` // or when it was last replaced or turned on again
}

// Path returns where the ritual store is kept: <config dir>/lt/rituals.json.
func Path() (string, error) {
	dir, err := configDirFunc()
	if err != nil {
		return "", fmt.Errorf("user config dir: %w", err)
	}
	return filepath.Join(dir, "lt", "rituals.json"), nil
}

// Load reads all rituals from the file at path, sorted by name. A missing
// file yields an empty list, not an error. An invalid entry is an error that
// names it: leaving it out would lose it at the next Save.
func Load(path string) ([]Ritual, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Ritual{}, nil
		}
		return nil, fmt.Errorf("read rituals %s: %w", path, err)
	}
	var all []Ritual
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("parse rituals %s: %w", path, err)
	}
	seen := make(map[string]bool, len(all))
	for _, r := range all {
		if err := validate(r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("%s: ritual %q is there twice", path, r.Name)
		}
		seen[r.Name] = true
	}
	out := append([]Ritual{}, all...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// validate checks the fields a user can set.
func validate(r Ritual) error {
	if !nameRe.MatchString(r.Name) {
		return fmt.Errorf("invalid ritual name %q", r.Name)
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return fmt.Errorf("ritual %q: the prompt must not be blank", r.Name)
	}
	if _, err := ParseSchedule(r.Schedule); err != nil {
		return fmt.Errorf("ritual %q: %w", r.Name, err)
	}
	if !filepath.IsAbs(r.Dir) {
		return fmt.Errorf("ritual %q: dir %q must be an absolute path", r.Name, r.Dir)
	}
	return nil
}

// Next returns the first scheduled moment after the last run, or after
// CreatedAt when that is later, so changing a ritual never makes it due.
func (r Ritual) Next(loc *time.Location) (time.Time, error) {
	s, err := ParseSchedule(r.Schedule)
	if err != nil {
		return time.Time{}, err
	}
	base := r.CreatedAt
	if r.LastRun.After(base) {
		base = r.LastRun
	}
	return s.Next(base.In(loc)), nil
}

// Save adds r to the file at path, or replaces the existing ritual with the
// same name. It validates the name, prompt, schedule, and directory; it fills
// CreatedAt with the current time when unset. The parent folder is created
// with mode 0700 and the file is written with mode 0600 via a temporary file
// in the same folder that is renamed into place.
func Save(path string, r Ritual) error {
	if err := validate(r); err != nil {
		return err
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = nowFunc().UTC().Truncate(time.Second)
	}
	all, err := Load(path)
	if err != nil {
		return err
	}
	replaced := false
	for i := range all {
		if all[i].Name == r.Name {
			all[i] = r
			replaced = true
			break
		}
	}
	if !replaced {
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return writeStore(path, all)
}

// Remove deletes the ritual with the given name from the file at path. It
// returns an error when no such ritual exists.
func Remove(path, name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("invalid ritual name %q", name)
	}
	all, err := Load(path)
	if err != nil {
		return err
	}
	out := make([]Ritual, 0, len(all))
	found := false
	for _, r := range all {
		if r.Name == name {
			found = true
			continue
		}
		out = append(out, r)
	}
	if !found {
		return fmt.Errorf("ritual %q not found", name)
	}
	return writeStore(path, out)
}

// Due returns the rituals in all that are enabled and whose next scheduled
// moment (counted from LastRun, or from CreatedAt when never run) is at or
// before now. Times of day are read in now's time zone. Each ritual appears at most once, so a machine that was off
// for a week runs a missed ritual once, not once per missed slot. The result
// keeps the order of all.
func Due(all []Ritual, now time.Time) []Ritual {
	out := make([]Ritual, 0, len(all))
	for _, r := range all {
		if !r.Enabled {
			continue
		}
		next, err := r.Next(now.Location())
		if err != nil {
			continue
		}
		if !next.After(now) {
			out = append(out, r)
		}
	}
	return out
}

// Lock reserves the store at path for one run-due. It creates a lock file
// next to the path holding the acquisition time. ok is false when another
// process holds a fresh lock; a lock older than two hours is stale and is
// taken over. The returned unlock releases the lock; calling it more than
// once or ignoring its effect is safe.
func Lock(path string) (unlock func(), ok bool, err error) {
	lockPath := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("create rituals dir: %w", err)
	}
	now := nowFunc()
	acquire := func() (bool, error) {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return false, nil
			}
			return false, fmt.Errorf("create lock %s: %w", lockPath, err)
		}
		if _, err := f.WriteString(now.UTC().Format(time.RFC3339Nano)); err != nil {
			_ = f.Close()
			_ = os.Remove(lockPath)
			return false, fmt.Errorf("write lock %s: %w", lockPath, err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(lockPath)
			return false, fmt.Errorf("close lock %s: %w", lockPath, err)
		}
		return true, nil
	}
	got, err := acquire()
	if err != nil {
		return nil, false, err
	}
	if got {
		return release(lockPath, now), true, nil
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, false, fmt.Errorf("read lock %s: %w", lockPath, err)
	}
	held, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		// Perhaps its owner has not written the time yet.
		st, err := os.Stat(lockPath)
		if err != nil {
			return nil, false, nil // released just now; the next run gets it
		}
		held = st.ModTime()
	}
	if now.Sub(held) <= lockStaleAfter {
		return nil, false, nil
	}
	// Stale: take it over. Another process may be doing the same, and must not
	// lose its new lock to this one. So only the holder of the guard removes a
	// lock, and only while it is still the one that was read above.
	guard := lockPath + ".takeover"
	if st, err := os.Stat(guard); err == nil && time.Since(st.ModTime()) > lockStaleAfter {
		_ = os.Remove(guard) // left by a crash
	}
	g, err := os.OpenFile(guard, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false, nil
	}
	_ = g.Close()
	defer func() { _ = os.Remove(guard) }()
	if still, err := os.ReadFile(lockPath); err != nil || string(still) != string(data) {
		return nil, false, nil
	}
	_ = os.Remove(lockPath)
	got, err = acquire()
	if err != nil {
		return nil, false, err
	}
	if got {
		return release(lockPath, now), true, nil
	}
	return nil, false, nil
}

// release removes the lock taken at the given time. It ignores a missing file,
// so unlock is idempotent, and leaves the lock of a later owner alone.
func release(lockPath string, taken time.Time) func() {
	return func() {
		data, err := os.ReadFile(lockPath)
		if err == nil && string(data) == taken.UTC().Format(time.RFC3339Nano) {
			_ = os.Remove(lockPath)
		}
	}
}

// writeStore writes all to path atomically: a temporary file in the same
// folder is filled, then renamed over the destination.
func writeStore(path string, all []Ritual) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create rituals dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".rituals-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp rituals file: %w", err)
	}
	tmpName := tmp.Name()
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("encode rituals: %w", err)
	}
	data = append(data, '\n')
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("write rituals %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close rituals %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename rituals %s: %w", path, err)
	}
	return nil
}

// InstallCommand returns the text the user must run to register the periodic
// "lt ritual run-due" call with the operating system, plus a short note about
// what it does. goos is the target OS ("windows", "darwin", or "linux"), exe
// is the absolute path of the lt executable, and everyMin is the interval in
// minutes (1-59). It never changes anything itself. On Windows conhost keeps the
// task from flashing a console window.
func InstallCommand(goos, exe string, everyMin int) (command string, note string, err error) {
	if everyMin < 1 || everyMin > 59 {
		return "", "", fmt.Errorf("interval must be between 1 and 59 minutes, got %d", everyMin)
	}
	for _, bad := range []string{`"`, `'`, "%", "\n", "\r"} {
		if strings.Contains(exe, bad) {
			return "", "", fmt.Errorf("executable path %q must not contain %q", exe, bad)
		}
	}
	switch strings.ToLower(goos) {
	case "windows":
		note = fmt.Sprintf("registers the Windows task \"LlamaTerm rituals\", running every %d minute(s)", everyMin)
		if !strings.ContainsAny(exe, " \t") {
			command = fmt.Sprintf(`schtasks /Create /F /SC MINUTE /MO %d /TN "LlamaTerm rituals" /TR "conhost.exe --headless %s ritual run-due"`, everyMin, exe)
			return command, note, nil
		}
		note += "; run it in the Command Prompt (cmd), PowerShell reads the quotes differently"
		command = fmt.Sprintf(
			`schtasks /Create /F /SC MINUTE /MO %d /TN "LlamaTerm rituals" /TR "conhost.exe --headless \"%s\" ritual run-due"`,
			everyMin, exe,
		)
		return command, note, nil
	case "darwin", "linux":
		if strings.ContainsAny(exe, "$`\\") {
			return "", "", fmt.Errorf("executable path %q has a character the shell would change", exe)
		}
		line := fmt.Sprintf(`*/%d * * * * "%s" ritual run-due`, everyMin, exe)
		command = fmt.Sprintf(`(crontab -l 2>/dev/null | grep -v '" ritual run-due$'; echo '%s') | crontab -`, line)
		note = "installs this crontab line, replacing an earlier one of lt and keeping all others: " + line
		return command, note, nil
	default:
		return "", "", fmt.Errorf("unsupported OS %q", goos)
	}
}
