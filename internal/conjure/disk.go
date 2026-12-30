package conjure

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Disk is the source for a real run: the files that the user named.
type Disk struct {
	// Keep is a folder in which nothing may be written: the one of lt itself.
	Keep string
	args []string
}

func (d Disk) withArgs(args []string) Disk {
	d.args = args
	return d
}

func sameFile(a, b fs.FileInfo) bool { return os.SameFile(a, b) }

func (d Disk) find(name string, write bool) (place, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return place{}, fmt.Errorf("%q is no file name", name)
	}
	named := isNamed(d.args, name)
	if !named && !write {
		return place{}, fmt.Errorf("it may only read files that you name, and %q is not one", name)
	}
	clean := cleanName(name)
	dir, base := filepath.Split(clean)
	if dir == "" {
		dir = "."
	}
	dir = filepath.Clean(dir)
	if write {
		if err := checkSystemName(clean, base); err != nil {
			return place{}, fmt.Errorf("it may not write %q: %w", name, err)
		}
		if !named && !isGranted(d.args, filepath.Dir(clean), isRegular, isFolder) {
			return place{}, errNotGranted(name)
		}
	}
	real, err := realFolder(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if write {
			return place{}, fmt.Errorf("there is no folder %s: make it first", dir)
		}
		return place{}, fmt.Errorf("there is no file %s", name)
	}
	if err != nil {
		return place{}, err
	}
	p := place{path: filepath.Join(real, base)}
	if write {
		if err := d.checkPlace(real, base, named); err != nil {
			return place{}, fmt.Errorf("it may not write %q: %w", name, err)
		}
	}
	stat := os.Stat
	if write {
		stat = os.Lstat // a link leads to a file that the user does not see
	}
	info, err := stat(p.path)
	if errors.Is(err, fs.ErrNotExist) {
		if write {
			err = checkNewName(base, named)
		} else {
			err = nil
		}
		return p, err
	}
	if err != nil {
		return place{}, err
	}
	if write && !named {
		return place{}, fmt.Errorf("%s is already there, and you did not name it", name)
	}
	if err := checkRegular(name, info); err != nil {
		return place{}, err
	}
	if write {
		if err := checkWritable(name, info); err != nil {
			return place{}, err
		}
	}
	p.exists, p.info = true, info
	p.text, err = readFile(p.path, info)
	if err != nil {
		return place{}, fmt.Errorf("%s: %w", name, err)
	}
	return p, nil
}

// checkPlace looks at where a name really leads.
func (d Disk) checkPlace(real, base string, named bool) error {
	for _, part := range append(strings.Split(real, string(filepath.Separator)), base) {
		if isRepositoryPart(part) {
			return errors.New("that belongs to the version control system")
		}
	}
	if d.Keep != "" {
		keep, err := realFolder(d.Keep)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil {
			if rel, err := filepath.Rel(keep, real); err == nil && filepath.IsLocal(rel) {
				return errors.New("that folder belongs to lt itself")
			}
		}
	}
	if !named && strings.HasPrefix(filepath.Base(real), ".") {
		return errors.New("it makes no new files in a hidden folder")
	}
	return nil
}

func isRegular(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

func isFolder(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}

func checkRegular(name string, info fs.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link: name the file that it leads to", name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", name)
	}
	return nil
}

func checkWritable(name string, info fs.FileInfo) error {
	// A rename would replace a file that nobody may write.
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("%s is write-protected", name)
	}
	if info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return fmt.Errorf("%s has special permissions", name)
	}
	return nil
}

// readFile reads the file that info describes, and no other that has taken its
// place since.
func readFile(path string, info fs.FileInfo) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if now, err := f.Stat(); err != nil || !os.SameFile(now, info) {
		return "", errors.New("the file was replaced just now")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxText+1))
	if err == nil && len(b) > maxText {
		err = fmt.Errorf("more than %d MB", maxText>>20)
	}
	return string(b), err
}

// step is one file that goes from one text to another. nil is no file at all.
type step struct {
	path     string
	old, new *string
	perm     fs.FileMode // of a file that is made
	temp     string
}

// ErrChanged means that a file is not as it was when the changes were shown.
var ErrChanged = errors.New("changed in the meantime")

// check makes sure that the file is still what the user was shown.
func (s *step) check() error {
	dir := filepath.Dir(s.path)
	if real, err := realFolder(dir); err != nil || real != dir {
		return fmt.Errorf("the folder %s %w", dir, ErrChanged)
	}
	info, err := os.Lstat(s.path)
	if s.old == nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%s %w: there is a file now", s.path, ErrChanged)
	}
	if err != nil {
		return fmt.Errorf("%s %w: %v", s.path, ErrChanged, err)
	}
	if err := errors.Join(checkRegular(s.path, info), checkWritable(s.path, info)); err != nil {
		return err
	}
	if text, err := readFile(s.path, info); err != nil {
		return fmt.Errorf("%s: %w", s.path, err)
	} else if text != *s.old {
		return fmt.Errorf("%s %w", s.path, ErrChanged)
	}
	s.perm = info.Mode().Perm()
	return nil
}

// prepare writes the new text into a file next to the real one.
func (s *step) prepare() (err error) {
	if s.new == nil {
		return nil
	}
	perm := s.perm
	if s.old != nil {
		perm = 0o600 // until it has its owner
	}
	temp := filepath.Join(filepath.Dir(s.path), ".lt-"+rand.Text()+".tmp")
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	s.temp = temp
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	if _, err := f.WriteString(*s.new); err != nil {
		return err
	}
	if s.old != nil {
		if err := keepOwner(f, s.path); err != nil {
			return fmt.Errorf("%s belongs to someone else, which cannot be kept: %w", s.path, err)
		}
		if err := f.Chmod(s.perm); err != nil {
			return err
		}
	}
	return f.Sync()
}

func (s *step) clear() {
	if s.temp != "" {
		_ = os.Remove(s.temp)
		s.temp = ""
	}
}

// Package-level so tests can make them fail.
var (
	replaceFileFunc = replaceFile
	placeFileFunc   = placeFile
)

// commit puts the file in place.
func (s *step) commit() error {
	switch {
	case s.new == nil:
		return os.Remove(s.path)
	case s.old == nil:
		return placeFileFunc(s.temp, s.path)
	}
	err := replaceFileFunc(s.temp, s.path)
	if err != nil {
		// Whatever went wrong half-way: the file must not be missing.
		if _, serr := os.Lstat(s.path); errors.Is(serr, fs.ErrNotExist) {
			if werr := os.WriteFile(s.path, []byte(*s.old), s.perm); werr != nil {
				return errors.Join(err, fmt.Errorf("and %s could not be put back: %w", s.path, werr))
			}
		}
	}
	return err
}

// ErrHalf means that changes were made and could not all be taken back.
var ErrHalf = errors.New("not everything could be put back")

// apply takes all steps or none.
func apply(steps []*step) (err error) {
	for _, s := range steps {
		if err := s.check(); err != nil {
			return err
		}
	}
	defer func() {
		for _, s := range steps {
			s.clear()
		}
	}()
	for _, s := range steps {
		if err := s.prepare(); err != nil {
			return fmt.Errorf("write next to %s: %w", s.path, err)
		}
	}
	for i, s := range steps {
		err := s.check()
		if err == nil {
			if err = s.commit(); err != nil {
				err = fmt.Errorf("write %s: %w", s.path, err)
			}
		}
		if err == nil {
			s.temp = ""
			continue
		}
		for _, done := range slices.Backward(steps[:i]) {
			back := &step{path: done.path, old: done.new, new: done.old, perm: done.perm}
			berr := back.check()
			if berr == nil {
				berr = back.prepare()
			}
			if berr == nil {
				berr = back.commit()
			}
			if berr != nil {
				back.clear()
				err = errors.Join(err, fmt.Errorf("%w: %s: %w", ErrHalf, done.path, berr))
			}
		}
		return err
	}
	return nil
}

// Apply makes the changes, all of them or none, after a copy of every old text
// is safe in u.
func Apply(changes []Change, command string, u Undo) error {
	steps := make([]*step, len(changes))
	for i, c := range changes {
		if c.Path == "" {
			return errors.New("a sample cannot be written")
		}
		steps[i] = &step{path: c.Path, new: &c.New, perm: c.perm}
		if c.Exists {
			steps[i].old = &c.Old
		}
	}
	id, err := u.save(command, steps)
	if err != nil {
		return fmt.Errorf("nothing was changed, because no copy could be kept for undo: %w", err)
	}
	err = apply(steps)
	if err != nil && !errors.Is(err, ErrHalf) {
		u.drop(id)
	}
	if err == nil {
		u.prune()
	}
	return err
}
