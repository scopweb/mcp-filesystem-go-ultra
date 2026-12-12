//go:build windows

package core

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// longComponentName resolves a Windows 8.3 short name (RUNNER~1, PROGRA~1) to
// the long name the directory entry actually has. os.ReadDir lists long names
// only, so an alias used to end the walk in directoryEntryName: the component
// looked missing and every later component kept the caller's spelling. The OS
// resolves the alias transparently, so the long form names the same file.
//
// A component that does not exist stays unresolved, because DiskPath keeps the
// caller's spelling for names that are not on disk yet. A symlink is left
// alone as well: the canonical resolver owns link targets, this only fixes the
// spelling of a real directory entry.
func longComponentName(dir, want string) (string, bool) {
	joined := filepath.Join(dir, want)
	info, err := os.Lstat(joined)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}
	name, err := longPathBase(joined)
	if err != nil {
		return "", false
	}
	if name == "" || name == "." || name == ".." || name == string(os.PathSeparator) {
		return "", false
	}
	return name, true
}

// longPathBase returns the base name of path as the file system spells it.
// GetLongPathNameW reports the length it needs when the buffer is too small,
// so one retry with that size covers paths beyond the first guess.
func longPathBase(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	size := uint32(512)
	for attempt := 0; attempt < 2; attempt++ {
		buf := make([]uint16, size)
		n, err := windows.GetLongPathName(p, &buf[0], size)
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", os.ErrInvalid
		}
		if n < size {
			return filepath.Base(windows.UTF16ToString(buf[:n])), nil
		}
		size = n + 1
	}
	return "", os.ErrInvalid
}
