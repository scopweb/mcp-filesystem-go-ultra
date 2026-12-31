package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The stderr of a failing git call is redacted where it is captured, so every
// error path that embeds it comes out clean without wrapping each of them.
// Stdout is never redacted: it carries diffs, file contents and the output of
// git credential fill.

func TestRunGitCapturedLimit_RedactsTheStderrOfAFailingGit(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")

	// Port 9 (discard) refuses at once and git quotes the URL it could not
	// reach, query included, in its own message. runGitCapturedLimit is where
	// that stderr is captured, so this is the single point that must redact.
	_, stderr, _, err := runGitCapturedLimit(context.Background(), dir, "git",
		[]string{"fetch", "https://127.0.0.1:9/x.git?access_token=SECRETDoNotLeak"},
		false, nil, false, gitCaptureCap)
	if err == nil {
		t.Fatal("want a failing git")
	}
	if strings.Contains(stderr, "SECRETDoNotLeak") {
		t.Errorf("stderr leaked the token: %q", stderr)
	}
	if strings.Contains(err.Error(), "SECRETDoNotLeak") {
		t.Errorf("the error leaked the token: %v", err)
	}
	if !strings.Contains(stderr, "<redacted>") {
		t.Errorf("the redaction marker is missing: %q", stderr)
	}
}

func TestRunGitCapturedLimit_KeepsTheStdoutOfAShowIntact(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.email", "t@example.com")
	mustGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("see https://host/x?token=ABC\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "a.txt")
	mustGit(t, dir, "commit", "-q", "-m", "init")

	stdout, _, _, err := runGitCapturedLimit(context.Background(), dir, "git",
		[]string{"show", "HEAD"}, false, nil, false, gitCaptureCap)
	if err != nil {
		t.Fatalf("git show: %v", err)
	}
	if !strings.Contains(stdout, "https://host/x?token=ABC") {
		t.Errorf("stdout lost the query of the content: %q", stdout)
	}
}

// TestRedactGitDestinations_KeepsEveryHostAndDropsEveryToken pins the
// "destination" metadata of fetch and push: each URL is redacted on its own
// and the results are joined afterwards, so no token survives and no
// destination is lost. Redacting the joined string would keep the first
// destination only, and redacting with redactGitURL would keep every token.
func TestRedactGitDestinations_KeepsEveryHostAndDropsEveryToken(t *testing.T) {
	dests := []string{
		"https://h1.example/x.git?access_token=SECRET1",
		"https://h2.example/y.git?access_token=SECRET2",
	}
	got := redactGitDestinations(dests)
	for _, token := range []string{"SECRET1", "SECRET2"} {
		if strings.Contains(got, token) {
			t.Errorf("destination leaked %s: %q", token, got)
		}
	}
	for _, host := range []string{"h1.example", "h2.example"} {
		if !strings.Contains(got, host) {
			t.Errorf("destination lost %s: %q", host, got)
		}
	}
}
