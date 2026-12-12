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
//
// A rooted path stays rooted. The root separator is not a component.
// Dropping it (Unix /tmp, or a Windows path like \dir) made the result
// relative to the process working directory, so the next call did not name
// the file just read. filepath.IsAbs is false for \dir; the separator still
// roots that path at the current drive.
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
	// Rooted, not filepath.IsAbs: \dir has no volume and IsAbs is false.
	rooted := strings.HasPrefix(rest, string(os.PathSeparator))
	rest = strings.TrimPrefix(rest, string(os.PathSeparator))
	if rest == "" {
		return cleaned, false
	}
	parts := strings.Split(rest, string(os.PathSeparator))
	parent := diskWalkRoot(vol, rooted)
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
		parent = joinDisk(vol, rooted, built)
	}
	return joinDisk(vol, rooted, built), nameDiffers
}

// diskWalkRoot is where the component walk starts. A rooted path with no
// volume still has a root; "." would look up the first component in the
// process working directory and could bind a different name.
func diskWalkRoot(vol string, rooted bool) string {
	if vol != "" && rooted {
		return vol + string(os.PathSeparator)
	}
	if rooted {
		return string(os.PathSeparator)
	}
	if vol != "" {
		return vol
	}
	return "."
}

func joinDisk(vol string, rooted bool, parts []string) string {
	body := strings.Join(parts, string(os.PathSeparator))
	if vol != "" {
		if body == "" {
			return vol
		}
		// A volume with a body keeps the separator, including drive-relative
		// C:foo. The tools pass absolute paths; this matches the previous join.
		return vol + string(os.PathSeparator) + body
	}
	if rooted {
		if body == "" {
			return string(os.PathSeparator)
		}
		return string(os.PathSeparator) + body
	}
	return body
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
	// ReadDir reports long names only. A Windows 8.3 alias (RUNNER~1) names an
	// existing entry that no listing contains, so resolve it before giving up.
	return longComponentName(dir, want)
}
