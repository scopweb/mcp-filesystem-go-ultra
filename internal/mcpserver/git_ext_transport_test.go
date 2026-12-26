package mcpserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An ext:: remote is a command line git runs to reach the remote. Git refuses
// the ext transport by default, but protocol.ext.allow=always in the
// repository's own .git/config turns it back on, so a fetch, pull or push on
// a repository the server did not write could run any program it names.
func TestExecGitCommand_RepositoryCannotAllowExtTransport(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	isolateGitConfig(t, dir)
	marker := filepath.Join(dir, "ran.txt")
	// In an ext:: address "% " is a literal space and "%%" a literal percent.
	exe := strings.NewReplacer("%", "%%", " ", "% ").Replace(filepath.ToSlash(buildMarkerExe(t, marker)))
	repo := filepath.Join(dir, "repo")
	mustGit(t, dir, "init", "-q", repo)
	mustGit(t, repo, "remote", "add", "origin", "ext::"+exe)
	mustGit(t, repo, "config", "--local", "protocol.ext.allow", "always")

	// The marker program does not speak the git protocol, so both fetches
	// fail; only the marker says whether the program ran.
	_ = exec.Command("git", "-C", repo, "fetch", "-q", "origin").Run()
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the control did not run the program, so the case proves nothing (%v)", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	_, _ = execGitCommand(repo, "git", "fetch", "-q", "origin")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the hardened fetch ran the ext:: remote's program (marker %v)", err)
	}
}
