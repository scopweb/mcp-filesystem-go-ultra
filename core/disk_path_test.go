package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiskPath_FixesComponentCase(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("case-insensitive directory entries")
	}
	dir := t.TempDir()
	full := filepath.Join(dir, "MixedCase.txt")
	if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrong := filepath.Join(dir, "mixedcase.txt")
	got, differs := DiskPath(wrong)
	if !differs {
		t.Fatalf("expected a name difference, got %q", got)
	}
	if filepath.Base(got) != "MixedCase.txt" {
		t.Fatalf("base = %q, want MixedCase.txt (full %q)", filepath.Base(got), got)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("absolute path became relative: %q", got)
	}
	assertSameFile(t, full, got)
}

func TestDiskPath_DriveLetterIsNotANameDifference(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive letters")
	}
	dir := t.TempDir()
	if len(dir) < 2 || dir[1] != ':' {
		t.Skip("temp dir has no drive letter")
	}
	flipped := strings.ToUpper(dir[:1]) + dir[1:]
	if flipped == dir {
		flipped = strings.ToLower(dir[:1]) + dir[1:]
	}
	base, baseDiffers := DiskPath(dir)
	got, differs := DiskPath(flipped)
	// An ancestor may already differ in case. Flipping only the drive letter
	// must not add a difference of its own.
	if differs != baseDiffers {
		t.Fatalf("drive-letter case changed the name-difference flag: %q (%v) vs %q (%v)", base, baseDiffers, got, differs)
	}
	if !strings.EqualFold(base, got) {
		t.Fatalf("drive-letter case changed the path: %q vs %q", base, got)
	}
}

func TestDiskPath_MissingLeafKeepsCallerSpelling(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "NotYet.txt")
	parent, parentDiffers := DiskPath(dir)
	got, differs := DiskPath(missing)
	if differs != parentDiffers {
		t.Fatalf("missing leaf changed the name-difference flag: parent %q (%v) leaf %q (%v)", parent, parentDiffers, got, differs)
	}
	if filepath.Base(got) != "NotYet.txt" {
		t.Fatalf("base = %q", filepath.Base(got))
	}
	if got != filepath.Join(parent, "NotYet.txt") {
		t.Fatalf("got %q, want %q", got, filepath.Join(parent, "NotYet.txt"))
	}
}

// Regression: trimming the root separator and not putting it back turned
// /tmp/x into tmp/x. The inspect tools then stat'd a path relative to the
// process working directory.
func TestDiskPath_AbsoluteStaysAbsolute(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{dir, file} {
		got, _ := DiskPath(in)
		if !filepath.IsAbs(got) {
			t.Fatalf("absolute path became relative: in %q out %q", in, got)
		}
		assertSameFile(t, in, got)
	}
}

func TestDiskPath_RelativeStaysRelative(t *testing.T) {
	got, _ := DiskPath(filepath.Join("no-such-diskpath-rel", "file.txt"))
	if got == "" || filepath.IsAbs(got) {
		t.Fatalf("relative path = %q", got)
	}
}

func TestDiskPath_VolumeLessRootStaysRooted(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume-less rooted paths")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	vol := filepath.VolumeName(wd)
	if vol == "" || !filepath.IsAbs(wd) {
		t.Skip("cwd has no drive")
	}
	bare := strings.TrimPrefix(wd, vol)
	if !strings.HasPrefix(bare, string(os.PathSeparator)) {
		t.Fatalf("stripped cwd has no root separator: %q", bare)
	}
	// filepath.IsAbs is false for \dir. The separator still roots the path
	// at the current drive; dropping it names a different file.
	got, _ := DiskPath(bare)
	if !strings.HasPrefix(got, string(os.PathSeparator)) || filepath.VolumeName(got) != "" {
		t.Fatalf("rooted path lost its root: in %q out %q", bare, got)
	}
	assertSameFile(t, bare, got)
}

func assertSameFile(t *testing.T, a, b string) {
	t.Helper()
	ai, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat %q: %v", a, err)
	}
	bi, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat %q (from %q): %v", b, a, err)
	}
	if !os.SameFile(ai, bi) {
		t.Fatalf("not the same file: %q vs %q", a, b)
	}
}
