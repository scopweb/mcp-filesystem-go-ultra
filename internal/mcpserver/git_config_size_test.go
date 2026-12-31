package mcpserver

// The command-bearing keys a repository's config defines are listed with
// `git config --get-regexp` and disarmed one by one. The listing is in the
// order of the config file, which the repository writes, so padding the file
// past the read cap used to push a driver behind the cut, where it was never
// emptied and git ran it.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// padGitConfig appends more than 1 MB of one harmless driver key, repeated,
// to the config in gitDir. A repeated key yields a single override, so the
// padding does not grow the command line.
func padGitConfig(t *testing.T, gitDir string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("[filter \"pad\"]\n")
	value := strings.Repeat("x", 1000)
	for i := 0; i < 1100; i++ {
		b.WriteString("\tclean = " + value + "\n")
	}
	f, err := os.OpenFile(filepath.Join(gitDir, "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		t.Fatal(err)
	}
}

func requireConfigListingOverOneMegabyte(t *testing.T, dir string) {
	t.Helper()
	listing := []string{"config", "--show-scope", "-z", "--get-regexp", gitDriverPattern}
	if _, _, cut, _ := runGitCapturedLimit(context.Background(), dir, "git", listing, false, nil, false, gitCaptureCap); !cut {
		t.Fatal("the driver listing fits in 1 MB, so the case proves nothing")
	}
}

// newPaddedFilterRepo makes a repository whose config is padded past 1 MB
// and then names filter.evil.clean, a program that writes marker, selected
// for a.txt by .gitattributes.
func newPaddedFilterRepo(t *testing.T, dir, marker string) string {
	t.Helper()
	command := filepath.ToSlash(buildMarkerExe(t, marker))
	if strings.Contains(command, " ") {
		command = "\"" + command + "\""
	}
	repo := filepath.Join(dir, "repo")
	mustGit(t, dir, "init", "-q", repo)
	padGitConfig(t, filepath.Join(repo, ".git"))
	mustGit(t, repo, "config", "--local", "filter.evil.clean", command)
	writeFileT(t, filepath.Join(repo, ".gitattributes"), "a.txt filter=evil\n")
	writeFileT(t, filepath.Join(repo, "a.txt"), "a\n")
	requireConfigListingOverOneMegabyte(t, repo)
	return repo
}

func TestExecGitCommand_DriverPastOneMegabyteOfConfigCannotRun(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	isolateGitConfig(t, dir)
	marker := filepath.Join(dir, "ran.txt")
	repo := newPaddedFilterRepo(t, dir, marker)

	_ = exec.Command("git", "-C", repo, "add", "--", "a.txt").Run()
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the control did not run the filter, so the case proves nothing (%v)", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	writeFileT(t, filepath.Join(repo, "a.txt"), "b\n")
	_, _ = execGitCommand(repo, "git", "add", "--", "a.txt")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the hardened add ran the filter defined past 1 MB of config (marker %v)", err)
	}
}

// Past gitCheckReadCap the command does not run at all: a driver behind the
// cut could not be disarmed.
func TestExecGitCommand_ConfigOverReadCapFailsClosed(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	isolateGitConfig(t, dir)
	marker := filepath.Join(dir, "ran.txt")
	repo := newPaddedFilterRepo(t, dir, marker)
	saved := gitCheckReadCap
	gitCheckReadCap = 64 << 10
	t.Cleanup(func() { gitCheckReadCap = saved })

	_, err := execGitCommand(repo, "git", "add", "--", "a.txt")
	if err == nil || !strings.Contains(err.Error(), "configuration of") || !strings.Contains(err.Error(), "too large to check") {
		t.Fatalf("want a too-large configuration error, got: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the filter ran although the configuration could not be checked (marker %v)", err)
	}
}

// The same padding in a checked-out submodule's own config.
func TestSubmoduleDriverOverrides_DriverPastOneMegabyteOfConfig(t *testing.T) {
	requireGit(t)
	base := t.TempDir()
	isolateGitConfig(t, base)

	sub := filepath.Join(base, "sub")
	mustGit(t, base, "init", "-q", sub)
	mustGit(t, sub, "config", "user.email", "t@example.com")
	mustGit(t, sub, "config", "user.name", "T")
	writeFileT(t, filepath.Join(sub, "f.txt"), "f\n")
	mustGit(t, sub, "add", "f.txt")
	mustGit(t, sub, "commit", "-q", "-m", "sub")

	repo := filepath.Join(base, "repo")
	mustGit(t, base, "init", "-q", repo)
	mustGit(t, repo, "config", "user.email", "t@example.com")
	mustGit(t, repo, "config", "user.name", "T")
	mustGit(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	mustGit(t, repo, "commit", "-q", "-m", "with submodule")

	checkout := filepath.Join(repo, "sub")
	padGitConfig(t, strings.TrimSpace(mustGit(t, checkout, "rev-parse", "--absolute-git-dir")))
	mustGit(t, checkout, "config", "filter.evil.clean", "echo pwned")
	requireConfigListingOverOneMegabyte(t, checkout)

	pairs, err := submoduleDriverOverrides(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if pairValue(pairs, "filter.evil.clean") != "" {
		t.Fatalf("the submodule driver past 1 MB of config was not emptied: %q", pairValue(pairs, "filter.evil.clean"))
	}
}
