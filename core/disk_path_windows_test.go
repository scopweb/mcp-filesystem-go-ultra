//go:build windows

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An 8.3 alias names an existing entry that os.ReadDir never lists, so the walk
// used to stop there and keep the caller's spelling for the rest of the path.
// The GitHub windows runner's TEMP is C:\Users\RUNNER~1\..., which is how
// TestDiskPath_FixesComponentCase failed on CI while passing on a machine
// whose temp path has no alias.
func TestDiskPath_ResolvesShortNameComponent(t *testing.T) {
	longDir := filepath.Join(t.TempDir(), "LongDirectoryNameForDiskPath")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(longDir, "MixedCase.txt")
	if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shortDir, ok, detail := distinctShortDir(longDir)
	if !ok {
		t.Skipf("volume did not provide a distinct 8.3 alias: %s", detail)
	}

	got, differs := DiskPath(filepath.Join(shortDir, "mixedcase.txt"))
	if !differs {
		t.Fatalf("expected a name difference, got %q", got)
	}
	if filepath.Base(got) != "MixedCase.txt" {
		t.Fatalf("base = %q, want MixedCase.txt (full %q)", filepath.Base(got), got)
	}
	if strings.Contains(filepath.Dir(got), "~") {
		t.Fatalf("an ancestor still uses an 8.3 alias: %q", got)
	}
	assertSameFile(t, full, got)
}

// A missing leaf under an alias keeps the caller's spelling and still reports
// the alias as a difference, exactly as a long ancestor would.
func TestDiskPath_ShortNameAncestorKeepsMissingLeaf(t *testing.T) {
	longDir := filepath.Join(t.TempDir(), "LongDirectoryNameForDiskPathLeaf")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shortDir, ok, detail := distinctShortDir(longDir)
	if !ok {
		t.Skipf("volume did not provide a distinct 8.3 alias: %s", detail)
	}

	parent, parentDiffers := DiskPath(shortDir)
	missing := filepath.Join(shortDir, "NotYet.txt")
	got, differs := DiskPath(missing)
	if differs != parentDiffers {
		t.Fatalf("alias changed the name-difference flag: parent %q (%v) leaf %q (%v)", parent, parentDiffers, got, differs)
	}
	if filepath.Base(got) != "NotYet.txt" {
		t.Fatalf("base = %q, want NotYet.txt", filepath.Base(got))
	}
	if got != filepath.Join(parent, "NotYet.txt") {
		t.Fatalf("got %q, want %q", got, filepath.Join(parent, "NotYet.txt"))
	}
}
