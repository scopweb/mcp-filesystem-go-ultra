package mcpserver

// Regression tests for issue #31 — `git show` of a blob or tree rev
// ("HEAD:path") duplicated the object content.
//
// Before the fix, gitShow always fetched a "header" with
// `git show --no-patch <rev>` and then the body with
// `git show --format= <rev>`. For a commit that is right (the header carries
// the metadata and the message). For a blob or a tree there IS no commit
// message: `git show --no-patch HEAD:file.txt` prints the file content
// itself. That content was therefore used as the "header", truncated with the
// commit-message label ("[commit message truncated: N lines total ...]") and
// then the full body was appended — so the file appeared twice and the label
// lied about what was being truncated.
//
// The fix probes the object type with `git cat-file -t` and skips the header
// phase for blobs and trees. Commits, tags and rev ranges keep the header:
// a range is not an object, so the probe fails and the commit flow applies.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitShow_BlobRevDoesNotDuplicateContent verifies that showing a blob
// returns its content exactly once, with no commit header and no
// commit-message truncation label.
func TestGitShow_BlobRevDoesNotDuplicateContent(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)

	content := "alpha line\nbeta line\ngamma line\n"
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	commitAll(t, dir, "init")

	engine := newGitTestEngine(t, dir)
	defer engine.Close()
	handler := newRegisteredGitHandler(engine)

	text := mcpText(t, callRegisteredGit(t, handler, map[string]interface{}{
		"action": "show",
		"path":   dir,
		"rev":    "HEAD:f.txt",
	}))

	if n := strings.Count(text, "alpha line"); n != 1 {
		t.Fatalf("blob content must appear exactly once, got %d occurrences:\n%s", n, text)
	}
	if !strings.Contains(text, "beta line") {
		t.Errorf("blob content missing from response:\n%s", text)
	}
	if strings.Contains(text, "commit message truncated") {
		t.Errorf("blob show must not carry the commit-message truncation label:\n%s", text)
	}
	if strings.Contains(text, "Author:") {
		t.Errorf("blob show must not carry a commit header:\n%s", text)
	}
}

// TestGitShow_TreeRevDoesNotDuplicateListing verifies the same for a tree rev
// ("HEAD:dir"): the directory listing appears once, not twice.
func TestGitShow_TreeRevDoesNotDuplicateListing(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)

	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a.txt"), []byte("a\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	commitAll(t, dir, "init")

	engine := newGitTestEngine(t, dir)
	defer engine.Close()
	handler := newRegisteredGitHandler(engine)

	text := mcpText(t, callRegisteredGit(t, handler, map[string]interface{}{
		"action": "show",
		"path":   dir,
		"rev":    "HEAD:sub",
	}))

	if n := strings.Count(text, "a.txt"); n != 1 {
		t.Fatalf("tree listing must appear exactly once, got %d occurrences:\n%s", n, text)
	}
	if strings.Contains(text, "commit message truncated") {
		t.Errorf("tree show must not carry the commit-message truncation label:\n%s", text)
	}
}

// TestGitShow_CommitKeepsHeaderAndBody is the guard for the normal flow: a
// commit rev still shows its metadata and message once, plus the body.
func TestGitShow_CommitKeepsHeaderAndBody(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)

	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	commitAll(t, dir, "add f.txt")

	engine := newGitTestEngine(t, dir)
	defer engine.Close()
	handler := newRegisteredGitHandler(engine)

	text := mcpText(t, callRegisteredGit(t, handler, map[string]interface{}{
		"action": "show",
		"path":   dir,
		"rev":    "HEAD",
	}))

	if !strings.Contains(text, "add f.txt") {
		t.Errorf("commit show must keep the commit message:\n%s", text)
	}
	if !strings.Contains(text, "Author:") {
		t.Errorf("commit show must keep the commit header:\n%s", text)
	}
	if n := strings.Count(text, "add f.txt"); n != 1 {
		t.Errorf("commit message must appear exactly once, got %d:\n%s", n, text)
	}
}

// TestGitObjectType verifies the object-type probe used by gitShow.
func TestGitObjectType(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)

	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	commitAll(t, dir, "init")

	engine := newGitTestEngine(t, dir)
	defer engine.Close()

	cases := []struct {
		rev  string
		want string
	}{
		{"HEAD", "commit"},
		{"HEAD:f.txt", "blob"},
		{"HEAD~1..HEAD", ""}, // not an object: unknown, keeps the commit flow
	}
	for _, tc := range cases {
		if got := gitObjectType(t.Context(), dir, tc.rev); got != tc.want {
			t.Errorf("gitObjectType(%q): got %q, want %q", tc.rev, got, tc.want)
		}
	}
}
