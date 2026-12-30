package conjure

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// Undo keeps the old texts of the files that commands changed, one folder per
// change, readable only by the user.
type Undo struct{ Dir string }

// So much is kept. The last change is kept whatever its size.
const (
	maxPast     = 20
	maxPastSize = 256 << 20
)

// Past is a change that can be undone.
type Past struct {
	ID      string     `json:"-"`
	Command string     `json:"command"`
	When    time.Time  `json:"when"`
	Files   []PastFile `json:"files"`
}

// PastFile is one file of a change.
type PastFile struct {
	Path string `json:"path"`
	Made bool   `json:"made,omitempty"` // the file did not exist before
	Old  string `json:"old,omitempty"`  // SHA-256 of the texts
	New  string `json:"new"`
}

var pastRe = regexp.MustCompile(`^\d{8}T\d{6}\.\d{9}-[A-Z0-9]+$`)

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// save keeps the old texts. The list of the files is written last: without it a
// folder does not count.
func (u Undo) save(command string, steps []*step) (id string, err error) {
	p := Past{Command: command, When: time.Now()}
	id = p.When.UTC().Format("20060102T150405.000000000") + "-" + rand.Text()[:8]
	dir := filepath.Join(u.Dir, id)
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			u.drop(id)
		}
	}()
	for i, s := range steps {
		f := PastFile{Path: s.path, Made: s.old == nil, New: hash(*s.new)}
		if s.old != nil {
			f.Old = hash(*s.old)
			if err := writeFile(filepath.Join(dir, strconv.Itoa(i)+".old"), []byte(*s.old)); err != nil {
				return "", err
			}
		}
		p.Files = append(p.Files, f)
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	return id, writeFile(filepath.Join(dir, "change.json"), b)
}

func (u Undo) drop(id string) {
	if pastRe.MatchString(id) {
		_ = os.RemoveAll(filepath.Join(u.Dir, id))
	}
}

// ids lists the folders, the newest first.
func (u Undo) ids() ([]string, error) {
	entries, err := os.ReadDir(u.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && pastRe.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	slices.Reverse(ids)
	return ids, nil
}

// prune forgets the oldest changes.
func (u Undo) prune() {
	ids, err := u.ids()
	if err != nil {
		return
	}
	var size int64
	for i, id := range ids {
		files, _ := os.ReadDir(filepath.Join(u.Dir, id))
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				size += info.Size()
			}
		}
		if i >= maxPast || i > 0 && size > maxPastSize {
			u.drop(id)
		}
	}
}

// List returns the changes that can be undone, the newest first.
func (u Undo) List() ([]Past, error) {
	ids, err := u.ids()
	if err != nil {
		return nil, err
	}
	var list []Past
	for _, id := range ids {
		b, err := os.ReadFile(filepath.Join(u.Dir, id, "change.json"))
		if err != nil {
			continue
		}
		var p Past
		if json.Unmarshal(b, &p) != nil || len(p.Files) == 0 {
			continue
		}
		p.ID = id
		list = append(list, p)
	}
	return list, nil
}

// Restore puts the files of p back to what they were, all of them or none. It
// refuses when one of them is no longer what the command made of it.
func (u Undo) Restore(p Past) error {
	var steps []*step
	for i, f := range p.Files {
		now, exists, err := current(f.Path)
		if err != nil {
			return err
		}
		if !exists {
			if f.Made {
				continue // already gone
			}
			return fmt.Errorf("%s is gone; its old text is in %s", f.Path, filepath.Join(u.Dir, p.ID, strconv.Itoa(i)+".old"))
		}
		if !f.Made && hash(now) == f.Old {
			continue // already as it was
		}
		if hash(now) != f.New {
			err := fmt.Errorf("%s was changed since: undo would lose that", f.Path)
			if !f.Made {
				err = fmt.Errorf("%w. Its old text is in %s", err, filepath.Join(u.Dir, p.ID, strconv.Itoa(i)+".old"))
			}
			return err
		}
		s := &step{path: f.Path, old: &now}
		if !f.Made {
			b, err := os.ReadFile(filepath.Join(u.Dir, p.ID, strconv.Itoa(i)+".old"))
			if err != nil {
				return err
			}
			old := string(b)
			if hash(old) != f.Old {
				return fmt.Errorf("the copy of %s is damaged", f.Path)
			}
			s.new = &old
		}
		steps = append(steps, s)
	}
	if err := apply(steps); err != nil {
		return err
	}
	u.drop(p.ID)
	return nil
}

func current(path string) (text string, exists bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if err := checkRegular(path, info); err != nil {
		return "", false, err
	}
	text, err = readFile(path, info)
	return text, true, err
}
