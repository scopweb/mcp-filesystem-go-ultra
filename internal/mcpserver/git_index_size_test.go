package mcpserver

// The repository safety check lists the whole index on every git call. A
// listing over runGitCaptured's 1 MB cap used to reach the parser with the
// truncation notice glued to its last path, and on Windows the notice's ":"
// made that path look like a drive or stream path, so a clean repository
// was refused.

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bigIndexEntries is enough for `git ls-files -z --stage` to pass 1 MB: each
// record is about 100 bytes.
const bigIndexEntries = 14000

func bigIndexPath(i int) string {
	return fmt.Sprintf("plugins/scp-webp-converter/vendor/pkg/src/file-%06d.php", i)
}

// newBigIndexRepo makes a repository whose index lists bigIndexEntries paths,
// all pointing at one blob, through `git update-index --index-info`, so no
// file is written per entry.
func newBigIndexRepo(t *testing.T) string {
	t.Helper()
	requireGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	blob := strings.TrimSpace(gitWithStdin(t, dir, "x\n", "hash-object", "-w", "--stdin"))
	var info strings.Builder
	for i := 0; i < bigIndexEntries; i++ {
		fmt.Fprintf(&info, "100644 %s\t%s\n", blob, bigIndexPath(i))
	}
	gitWithStdin(t, dir, info.String(), "update-index", "--index-info")
	return dir
}

func gitWithStdin(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func TestGitRepoSafetyCheck_IndexListingOverOneMegabyte(t *testing.T) {
	dir := newBigIndexRepo(t)

	start := time.Now()
	err := gitRepoSafetyCheck(context.Background(), dir)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("a clean index over 1 MB was refused (%v): %v", elapsed, err)
	}

	entries, err := gitIndexEntries(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != bigIndexEntries {
		t.Fatalf("got %d entries, want %d", len(entries), bigIndexEntries)
	}
	if last := entries[len(entries)-1].path; last != bigIndexPath(bigIndexEntries-1) {
		t.Fatalf("last entry %q, want %q", last, bigIndexPath(bigIndexEntries-1))
	}
}

// An unsafe entry behind the first megabyte must still be found: checking
// only what fits under the old cap would let it through.
func TestGitRepoSafetyCheck_UnsafeEntryPastOneMegabyte(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	paths := make([]string, 0, bigIndexEntries+1)
	for i := 0; i < bigIndexEntries; i++ {
		paths = append(paths, bigIndexPath(i))
	}
	// Sorts after every plugins/ path, so it is the last record listed.
	paths = append(paths, "zzz/../outside/secret.txt")
	forgeGitIndex(t, filepath.Join(dir, ".git"), paths)

	listing := []string{"ls-files", "-z", "--stage", "--full-name", "--", ":(top)"}
	if _, _, cut, _ := runGitCapturedLimit(context.Background(), dir, "git", listing, false, nil, false, gitCaptureCap); !cut {
		t.Fatal("the listing fits in 1 MB, so the unsafe entry is not past the old cap and the case proves nothing")
	}

	err := gitRepoSafetyCheck(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "outside the working tree") {
		t.Fatalf("the unsafe entry past 1 MB was not refused: %v", err)
	}
}

// Past gitIndexReadCap the check fails closed with its own reason, not with
// a path read out of a partial listing.
func TestGitRepoSafetyCheck_IndexOverReadCapFailsClosed(t *testing.T) {
	dir := newBigIndexRepo(t)
	saved := gitIndexReadCap
	gitIndexReadCap = 64 << 10
	t.Cleanup(func() { gitIndexReadCap = saved })

	err := gitRepoSafetyCheck(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "too large to check") || strings.Contains(err.Error(), "outside the working tree") {
		t.Fatalf("want a too-large error, got: %v", err)
	}
}

// runGitCaptured keeps its 1 MB cap and its notice for every other action.
func TestRunGitCaptured_TruncationUnchanged(t *testing.T) {
	dir := newBigIndexRepo(t)
	const notice = "\n[TRUNCADO: salida git cortada a 1MB]\n"
	out, err := runGitCaptured(context.Background(), dir, "git", []string{"ls-files", "-z", "--stage"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, notice) || len(out) != gitCaptureCap+len(notice) {
		t.Fatalf("len=%d, want %d ending in the notice", len(out), gitCaptureCap+len(notice))
	}
}
