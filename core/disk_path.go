package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DiskPath returns path with each existing component replaced by the name the
// directory entry actually has. Missing components keep the caller's spelling.
// nameDiffers is true only when an existing component's name differs, not when
// the only change would be the drive letter (C: vs c:). The edit is not
// rejected: on Windows the write already hit the right file, and on Linux a
// case difference is a different file that this function will not invent.
func DiskPath(path string) (shown string, nameDiffers bool) {
	if path == "" {
		return path, false
	}
	cleaned := filepath.Clean(path)
	vol := filepath.VolumeName(cleaned)
	rest := cleaned
	if vol != "" {
		rest = strings.TrimPrefix(cleaned, vol)
	}
	rest = strings.TrimPrefix(rest, string(os.PathSeparator))
	if rest == "" {
		return cleaned, false
	}
	parts := strings.Split(rest, string(os.PathSeparator))
	parent := vol
	if vol != "" && filepath.IsAbs(cleaned) {
		parent = vol + string(os.PathSeparator)
	}
	built := make([]string, 0, len(parts))
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		name, ok := directoryEntryName(parent, part)
		if !ok {
			built = append(built, parts[i:]...)
			break
		}
		if name != part {
			nameDiffers = true
		}
		built = append(built, name)
		parent = joinDisk(vol, built)
	}
	return joinDisk(vol, built), nameDiffers
}

func joinDisk(vol string, parts []string) string {
	body := strings.Join(parts, string(os.PathSeparator))
	if vol == "" {
		if filepath.IsAbs(body) {
			return body
		}
		return body
	}
	if body == "" {
		return vol
	}
	return vol + string(os.PathSeparator) + body
}

func directoryEntryName(dir, want string) (string, bool) {
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if entry.Name() == want {
			return entry.Name(), true
		}
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return "", false
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), want) {
			return entry.Name(), true
		}
	}
	return "", false
}
