// Package jobs keeps a record of every background run: what it was asked,
// where it works and how it ended. One file per job, so that the process doing
// the work and the commands looking at it need no common lock.
package jobs

import (
	"crypto/rand"
	"encoding/hex"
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

// State is how far a job is.
type State string

// The states of a job. Lost is never stored: it is what a running job whose
// process is gone is reported as.
const (
	Running State = "running"
	Ready   State = "ready" // finished, with changes to merge
	Failed  State = "failed"
	Merged  State = "merged"
	Dropped State = "dropped"
	Lost    State = "lost"
)

// startGrace is how long a new job may take to report its process.
const startGrace = time.Minute

// Job is the record of one background run.
type Job struct {
	ID        string    `json:"id"`
	Task      string    `json:"task"`
	Repo      string    `json:"repo"` // top of the user's checkout
	Dir       string    `json:"dir"`  // the job's own worktree
	Branch    string    `json:"branch"`
	Base      string    `json:"base"` // commit it started from
	Check     string    `json:"check,omitempty"`
	AllowExec bool      `json:"allow_exec,omitempty"`
	State     State     `json:"state"`
	PID       int       `json:"pid,omitempty"`
	Process   string    `json:"process,omitempty"` // Identity of PID
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished,omitzero"`
	Files     []string  `json:"files,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Seams for tests.
var (
	nowFunc      = time.Now
	identityFunc = Identity
)

var idPattern = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{4}$`)

// NewID returns an identifier that sorts by time and may be used in names of
// branches and folders.
func NewID() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return nowFunc().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// Store is a folder of records.
type Store struct{ dir string }

// Open returns the store in dir, which need not exist yet.
func Open(dir string) *Store { return &Store{dir: dir} }

// LogPath is where the output of a job goes.
func (s *Store) LogPath(id string) string { return filepath.Join(s.dir, id+".log") }

// Save writes a record, replacing an older one.
func (s *Store) Save(j *Job) error {
	if !idPattern.MatchString(j.ID) {
		return fmt.Errorf("invalid job id %q", j.ID)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, "."+j.ID+"-*.tmp") // 0o600
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(s.dir, j.ID+".json"))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// List returns all records, the newest first. The error names records that
// cannot be read; the others are returned with it.
func (s *Store) List() ([]*Job, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []*Job
	var bad []error
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !idPattern.MatchString(id) {
			continue
		}
		j, err := s.load(id)
		if err != nil {
			bad = append(bad, err)
			continue
		}
		all = append(all, j)
	}
	sort.Slice(all, func(a, b int) bool { return all[a].ID > all[b].ID })
	return all, errors.Join(bad...)
}

// Find returns the job whose id starts with prefix, if there is exactly one.
func (s *Store) Find(prefix string) (*Job, error) {
	all, err := s.List()
	var found []*Job
	for _, j := range all {
		if prefix != "" && strings.HasPrefix(j.ID, prefix) {
			found = append(found, j)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return nil, fmt.Errorf("%d jobs start with %q", len(found), prefix)
	case err != nil:
		return nil, err
	}
	return nil, fmt.Errorf("no job %q", prefix)
}

func (s *Store) load(id string) (*Job, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
	if err != nil {
		return nil, err
	}
	var j Job
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("job %s: %w", id, err)
	}
	if j.ID != id {
		return nil, fmt.Errorf("job %s: the record names %q", id, j.ID)
	}
	if j.State == Running && !j.alive() {
		j.State = Lost
	}
	return &j, nil
}

func (j *Job) alive() bool {
	if j.PID == 0 {
		return nowFunc().Sub(j.Started) < startGrace
	}
	return j.Process != "" && identityFunc(j.PID) == j.Process
}
