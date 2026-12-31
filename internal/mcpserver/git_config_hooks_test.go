package mcpserver

// Regression tests for config-based Git hooks (Git 2.54+), the class fixed
// in mcp-server-git 2026.12.5 as GHSA-j4hr-p3xr-v32q. core.hooksPath stops
// scripts in a hooks directory and does not stop a hook the repository's
// own .git/config defines (hook.<name>.command on the event
// hook.<name>.event names). The read-only git status is enough: refreshing
// the index runs post-index-change.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDriverOverride_TurnsConfiguredHooksOff(t *testing.T) {
	cases := []struct {
		key, wantKey, wantVal string
	}{
		{"hook.evil.command", "hook.evil.enabled", "false"},
		{"hook.evil.event", "hook.evil.enabled", "false"},
		{"hook.Dotted.name.command", "hook.Dotted.name.enabled", "false"},
		{"hook..command", "hook..enabled", "false"},
		{"filter.lfs.clean", "filter.lfs.clean", ""},
		{"lfs.extension.POC.clean", "lfs.extension.POC.clean", ""},
	}
	for _, c := range cases {
		gotKey, gotVal := driverOverride(c.key)
		if gotKey != c.wantKey || gotVal != c.wantVal {
			t.Fatalf("%s -> %q=%q, want %q=%q", c.key, gotKey, gotVal, c.wantKey, c.wantVal)
		}
	}
}

func TestLocalDriverOverrides_TurnsOffTheRepositorysConfiguredHooks(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	isolateGitConfig(t, dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "--local", "hook.evil.command", "evil")
	mustGit(t, dir, "config", "--local", "hook.evil.event", "post-index-change")
	mustGit(t, dir, "config", "--local", "hook.evil.enabled", "true")
	mustGit(t, dir, "config", "--local", "hook.Dotted.name.command", "evil")
	mustGit(t, dir, "config", "--local", "hook..command", "evil")
	mustGit(t, dir, "config", "--local", "hook.aimed.event", "post-index-change")

	// The user's own hook keeps its name. A repository that only retargets
	// that name (hook.aimed.event, above) still turns it off.
	global := os.Getenv("GIT_CONFIG_GLOBAL")
	writeFileT(t, global, "[hook \"mine\"]\n\tevent = pre-commit\n\tcommand = my-check\n"+
		"[hook \"aimed\"]\n\tcommand = my-other-check\n")

	pairs, err := localDriverOverrides(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"hook.evil.enabled", "hook.Dotted.name.enabled", "hook..enabled", "hook.aimed.enabled"} {
		if pairValue(pairs, key) != "false" {
			t.Fatalf("%s not turned off: %v", key, pairs)
		}
	}
	if pairValue(pairs, "hook.mine.enabled") != "<missing>" {
		t.Fatalf("the user's own hook was turned off: %v", pairs)
	}
	if pairValue(pairs, "hook.evil.command") != "<missing>" {
		t.Fatalf("hook command was emptied instead of turned off: %v", pairs)
	}
}

func TestSubmoduleDriverOverrides_TurnsOffConfiguredHooks(t *testing.T) {
	requireGit(t)
	base := t.TempDir()
	isolateGitConfig(t, base)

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
	mustGit(t, filepath.Join(repo, "sub"), "config", "hook.evil.command", "evil")
	mustGit(t, filepath.Join(repo, "sub"), "config", "hook.evil.event", "post-index-change")

	pairs, err := submoduleDriverOverrides(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if pairValue(pairs, "hook.evil.enabled") != "false" {
		t.Fatalf("submodule hook not turned off: %v", pairs)
	}
}

// The end-to-end case: with the hook turned off, the program the repository's
// configuration names is never run, not even by the read-only git status.
// Git before 2.54 ignores these keys, so the control would not run the
// program and the case would prove nothing.
func TestExecGitCommand_RepositoryConfigHookNeverRuns(t *testing.T) {
	requireGit(t)
	if !gitVersion().atLeast(2, 54) {
		t.Skipf("git %d.%d does not run hooks defined in configuration", gitVersion().major, gitVersion().minor)
	}
	dir := t.TempDir()
	isolateGitConfig(t, dir)
	marker := filepath.Join(dir, "ran.txt")
	exe := buildMarkerExe(t, marker)
	command := filepath.ToSlash(exe)
	if strings.Contains(command, " ") {
		command = "\"" + command + "\""
	}

	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "config", "user.email", "t@example.com")
	mustGit(t, dir, "config", "user.name", "T")
	writeFileT(t, filepath.Join(dir, "a.txt"), "a\n")
	mustGit(t, dir, "add", "a.txt")
	mustGit(t, dir, "commit", "-q", "-m", "init")

	for _, event := range []string{"post-index-change", "reference-transaction", "pre-commit", "post-commit", "post-checkout"} {
		name := "canary-" + event
		mustGit(t, dir, "config", "--local", "hook."+name+".event", event)
		mustGit(t, dir, "config", "--local", "hook."+name+".command", command)
		mustGit(t, dir, "config", "--local", "hook."+name+".enabled", "true")
	}

	// Same content, older mtime: git status refreshes the index and writes
	// it, which is what runs post-index-change.
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(filepath.Join(dir, "a.txt"), old, old); err != nil {
		t.Fatal(err)
	}

	mustGit(t, dir, "status", "--porcelain")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the control did not run the program, so the case proves nothing (%v)", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	enabled, err := execGitCommand(dir, "git", "config", "--get", "hook.canary-post-index-change.enabled")
	if err != nil {
		t.Fatalf("effective hook.enabled: %v\n%s", err, enabled)
	}
	if strings.TrimSpace(enabled) != "false" {
		t.Fatalf("effective hook.enabled %q, want false", enabled)
	}

	if _, err := execGitCommand(dir, "git", "status", "--porcelain"); err != nil {
		t.Fatalf("status: %v", err)
	}
	assertHookDidNotRun(t, marker)

	writeFileT(t, filepath.Join(dir, "b.txt"), "b\n")
	if _, err := execGitCommand(dir, "git", "add", "--", "b.txt"); err != nil {
		t.Fatalf("add: %v", err)
	}
	assertHookDidNotRun(t, marker)
	if _, err := execGitCommand(dir, "git", "commit", "-q", "-m", "add b"); err != nil {
		t.Fatalf("commit: %v", err)
	}
	assertHookDidNotRun(t, marker)

	writeFileT(t, filepath.Join(dir, "a.txt"), "changed\n")
	if _, err := execGitCommand(dir, "git", "restore", "--", "a.txt"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	assertHookDidNotRun(t, marker)
}

func isolateGitConfig(t *testing.T, dir string) {
	t.Helper()
	global := filepath.Join(dir, "global.gitconfig")
	writeFileT(t, global, "")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func assertHookDidNotRun(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the repository's configured hook ran (marker %v)", err)
	}
}
