package mcpserver

// Regression tests for the Git LFS hardening aligned with mcp-server-git
// v2.6.0 (2026.11.27), which fixed GHSA-6663-fm5v-gqm5: a repository's own
// .git/config can name a program in a Git LFS key, and the trusted git-lfs
// driver runs it. The read-only `git status` is enough: it applies the clean
// filter to a file whose stat data differs from the index, so no network and
// no LFS object are needed.
//
// Each test names the advisory it pins.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// --- GHSA-6663-fm5v-gqm5: the programs the repository names for Git LFS ---

// lfsProgramKeys are the keys of a repository's own configuration that name
// a program for Git LFS: an extension's clean and smudge, and a transfer
// agent's path and args. The subsection may be empty, as a driver's name may
// be (GHSA-pm7p-vphh-2cg7).
var lfsProgramKeys = []string{
	"lfs.extension.poc.clean",
	"lfs.extension.poc.smudge",
	"lfs.extension..smudge",
	"lfs.customtransfer.poc.path",
	"lfs.customtransfer.poc.args",
	"lfs.standalonetransferagent",
}

func TestLocalDriverOverrides_EmptiesTheRepositorysLFSPrograms(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	for _, key := range lfsProgramKeys {
		mustGit(t, dir, "config", "--local", key, "program")
	}

	pairs, err := localDriverOverrides(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range lfsProgramKeys {
		if pairValue(pairs, key) != "" {
			t.Fatalf("%s not emptied: %v", key, pairs)
		}
	}
}

// The scope the user wrote is the user's own: `git lfs install` writes the
// driver there, and their own extension programs keep working.
func TestLocalDriverOverrides_KeepsTheUsersOwnLFSPrograms(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	global := filepath.Join(dir, "global.gitconfig")
	writeFileT(t, global, "[lfs \"extension.mine\"]\n\tclean = my-clean\n"+
		"[lfs \"customtransfer.mine\"]\n\tpath = my-agent\n"+
		"[lfs]\n\tstandalonetransferagent = mine\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	mustGit(t, dir, "init", "-q")

	pairs, err := localDriverOverrides(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"lfs.extension.mine.clean", "lfs.customtransfer.mine.path", "lfs.standalonetransferagent"} {
		if pairValue(pairs, key) != "<missing>" {
			t.Fatalf("the user's own %s was emptied: %v", key, pairs)
		}
	}

	out, err := execGitCommand(dir, "git", "config", "--get", "lfs.extension.mine.clean")
	if err != nil {
		t.Fatalf("effective extension: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "my-clean" {
		t.Fatalf("the user's own LFS program was removed: %q", out)
	}
}

// A download also runs the SSH command, the credential helper and the askpass
// program the repository names for an endpoint it chooses, and no key can pin
// them. Turning the download off covers that part.
func TestGitSafeEnviron_SetsLFSSkipSmudge(t *testing.T) {
	t.Setenv("GIT_LFS_SKIP_SMUDGE", "0")
	env := gitSafeEnviron(gitSafeConfigPairs(t.TempDir()))
	found := false
	for _, e := range env {
		if e == "GIT_LFS_SKIP_SMUDGE=1" {
			found = true
			continue
		}
		if strings.HasPrefix(e, "GIT_LFS_SKIP_SMUDGE=") {
			t.Fatalf("GIT_LFS_SKIP_SMUDGE overridden: %q", e)
		}
	}
	if !found {
		t.Fatal("GIT_LFS_SKIP_SMUDGE=1 missing from the git environment")
	}
}

// The end-to-end case: with the extension emptied, the program the
// repository's configuration names for Git LFS is never run, not even by the
// read-only `git status`.
func TestExecGitCommand_RepositoryLFSProgramNeverRuns(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	exe := buildMarkerExe(t, marker)
	standIn := buildLFSStandIn(t)

	// The repository is committed BEFORE the LFS driver exists, so the
	// commit itself does not run the filter.
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "t@example.com")
	mustGit(t, dir, "config", "user.name", "T")
	writeFileT(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=lfs -text\n")
	writeFileT(t, filepath.Join(dir, "a.bin"), "a\n")
	mustGit(t, dir, "add", ".gitattributes", "a.bin")
	mustGit(t, dir, "commit", "-q", "-m", "init")

	// Now the user's configuration carries the Git LFS driver, the way
	// `git lfs install` writes it, and the repository's own configuration
	// names a program for it.
	global := filepath.Join(dir, "global.gitconfig")
	// A git config value takes backslashes literally only when they are
	// escaped, so the path of the stand-in is written with slashes.
	writeFileT(t, global, "[filter \"lfs\"]\n\tclean = "+filepath.ToSlash(standIn)+" clean %f\n"+
		"\tsmudge = "+filepath.ToSlash(standIn)+" smudge %f\n\trequired = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("LFS_STANDIN_REPO", dir)
	mustGit(t, dir, "config", "--local", "lfs.extension.poc.clean", exe)

	// The file's stat data differs from the index, the way an unpacked
	// archive or a shared folder leaves it: the same content, a newer
	// timestamp. Git then reads the file again, and reading it applies the
	// clean filter. A file whose SIZE differs does not need that: git
	// reports it as modified without reading it.
	now := time.Now()
	if err := os.Chtimes(filepath.Join(dir, "a.bin"), now, now); err != nil {
		t.Fatal(err)
	}

	// Control: a plain git runs the program the repository names. Without
	// it the case would prove nothing.
	mustGit(t, dir, "status", "--porcelain")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the control did not run the program, so the case proves nothing (%v)", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// The hardened path must not run it.
	if _, err := execGitCommand(dir, "git", "status", "--porcelain"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the repository's Git LFS program ran (marker %v)", err)
	}
}

// A submodule's own configuration names programs for Git LFS too, and the
// git-lfs that runs there reads the submodule's configuration.
func TestSubmoduleDriverOverrides_EmptiesTheSubmodulesLFSPrograms(t *testing.T) {
	requireGit(t)
	base := t.TempDir()

	sub := filepath.Join(base, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, sub, "init", "-q")
	mustGit(t, sub, "config", "user.email", "t@example.com")
	mustGit(t, sub, "config", "user.name", "T")
	writeFileT(t, filepath.Join(sub, "f.txt"), "f\n")
	mustGit(t, sub, "add", "f.txt")
	mustGit(t, sub, "commit", "-q", "-m", "sub")

	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "config", "user.email", "t@example.com")
	mustGit(t, repo, "config", "user.name", "T")
	mustGit(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	mustGit(t, repo, "commit", "-q", "-m", "with submodule")

	mustGit(t, filepath.Join(repo, "sub"), "config", "lfs.extension.poc.clean", "program")

	pairs, err := submoduleDriverOverrides(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if pairValue(pairs, "lfs.extension.poc.clean") != "" {
		t.Fatalf("submodule LFS program not emptied: %v", pairs)
	}
}

// buildLFSStandIn builds a stand-in for git-lfs: a filter that reads the
// LFS keys with `git config` and runs what they name, the way Git LFS does.
// The test then sees exactly the configuration and environment the real one
// would see. The real git-lfs runs the command through a shell; this one
// runs it directly, which keeps the test portable and pins the same
// property: the program the repository names is not started.
func buildLFSStandIn(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	prog := `package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	file := ""
	if len(os.Args) > 2 {
		file = os.Args[2]
	}
	repo := os.Getenv("LFS_STANDIN_REPO")
	if mode == "clean" {
		if program := gitConfig(repo, "lfs.extension.poc.clean"); program != "" {
			run(program)
		}
	}
	if file != "" {
		if !filepath.IsAbs(file) && repo != "" {
			file = filepath.Join(repo, file)
		}
		if data, err := os.ReadFile(file); err == nil {
			os.Stdout.Write(data)
		}
	}
}

func gitConfig(repo, key string) string {
	args := []string{"config", "--get", key}
	if repo != "" {
		args = append([]string{"-C", repo}, args...)
	}
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func run(program string) {
	cmd := exec.Command(program)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run()
}
`
	if err := os.WriteFile(src, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "git-lfs-stand-in")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the git-lfs stand-in: %v\n%s", err, b)
	}
	return out
}
