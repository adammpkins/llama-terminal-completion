package conjure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// checkSystemName refuses names that Windows would take for something else.
func checkSystemName(clean, base string) error {
	if strings.HasPrefix(clean, `\\.\`) || strings.HasPrefix(clean, `\\?\`) || strings.HasPrefix(clean, `\??\`) {
		return errors.New("that is a device path")
	}
	if vol := filepath.VolumeName(clean); vol != "" && !filepath.IsAbs(clean) {
		return errors.New("a drive letter needs a full path")
	}
	return checkWindowsName(base)
}

// realFolder returns where a folder really is: without links, junctions and
// short names. filepath.EvalSymlinks does not follow junctions.
func realFolder(dir string) (string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", dir)
	}
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) <= len(buf) {
			break
		}
		buf = make([]uint16, n+1)
	}
	real := windows.UTF16ToString(buf)
	if rest, ok := strings.CutPrefix(real, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}
	return strings.TrimPrefix(real, `\\?\`), nil
}

func keepOwner(*os.File, string) error { return nil } // replaceFile keeps it

var replaceFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

// replaceFile puts temp in the place of path, which keeps its access rights and
// attributes.
func replaceFile(temp, path string) error {
	from, err := windows.UTF16PtrFromString(longPath(temp))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return err
	}
	ok, _, err := replaceFileW.Call(uintptr(unsafe.Pointer(to)), uintptr(unsafe.Pointer(from)), 0, 0, 0, 0)
	if ok != 0 {
		return nil
	}
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return os.Rename(temp, path) // a file system without access rights
	}
	return err
}

// placeFile gives temp its name, unless there is a file of that name.
func placeFile(temp, path string) error {
	from, err := windows.UTF16PtrFromString(longPath(temp))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

func longPath(p string) string {
	if len(p) < 240 {
		return p
	}
	if rest, ok := strings.CutPrefix(p, `\\`); ok {
		return `\\?\UNC\` + rest
	}
	return `\\?\` + p
}
