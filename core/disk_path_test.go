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
	_, differs := DiskPath(flipped)
	if differs {
		t.Fatalf("drive-letter case flagged as a name difference: %s", flipped)
	}
}

func TestDiskPath_MissingLeafKeepsCallerSpelling(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "NotYet.txt")
	got, differs := DiskPath(missing)
	if differs {
		t.Fatalf("missing leaf flagged: %q", got)
	}
	if filepath.Base(got) != "NotYet.txt" {
		t.Fatalf("base = %q", filepath.Base(got))
	}
}
