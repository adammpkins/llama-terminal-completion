//go:build !windows

package conjure

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

func checkSystemName(string, string) error { return nil }

// realFolder returns where a folder really is, without links.
func realFolder(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// keepOwner gives f the owner and the group of the file at path.
func keepOwner(f *os.File, path string) error {
	was, err := os.Lstat(path)
	if err != nil {
		return err
	}
	now, err := f.Stat()
	if err != nil {
		return err
	}
	w, ok1 := was.Sys().(*syscall.Stat_t)
	n, ok2 := now.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 || w.Uid == n.Uid && w.Gid == n.Gid {
		return nil
	}
	return f.Chown(int(w.Uid), int(w.Gid))
}

func replaceFile(temp, path string) error { return os.Rename(temp, path) }

// placeFile gives temp its name, unless there is a file of that name: a rename
// would replace it.
func placeFile(temp, path string) error {
	err := os.Link(temp, path)
	if err == nil {
		_ = os.Remove(temp) // it is in place
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	// A file system without hard links.
	text, err := os.ReadFile(temp)
	if err != nil {
		return err
	}
	info, err := os.Stat(temp)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	_ = os.Remove(temp)
	return nil
}
