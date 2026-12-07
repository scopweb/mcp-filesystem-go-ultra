package core

// Regression tests for issue #31 — search_files published a single
// hidden_count that mixed three different reasons for skipping an entry, and
// the schema/help documented it as "entries skipped by .gitignore/.cursorignore/
// .fsultraignore (0 when no_ignore:true)".
//
// That was wrong on both counts:
//   - secret paths and the hardcoded build/cache directories were counted
//     too, and
//   - those two are skipped in EVERY mode, so the count is not 0 with
//     no_ignore:true.
//
// The payload now publishes hidden_breakdown: {ignored, secret, build_dir},
// so a client can tell a trustworthy 0 from a count that only reflected
// build directories.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// writeHiddenFixture creates a file (and its parent dirs) inside dir.
func writeHiddenFixture(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// hiddenFixture plants one entry per skip reason plus a normal file.
func hiddenFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeHiddenFixture(t, dir, ".gitignore", "ignored.txt\n")
	writeHiddenFixture(t, dir, "ignored.txt", "needle\n")               // ignored
	writeHiddenFixture(t, dir, ".env", "needle\n")                      // secret
	writeHiddenFixture(t, dir, "node_modules/pkg/index.js", "needle\n") // build dir
	writeHiddenFixture(t, dir, "main.go", "needle\n")                   // normal
	return dir
}

// searchHiddenFixture runs a content search with the native walk (the
// ripgrep backend applies its own exclusions and cannot report the
// breakdown).
func searchHiddenFixture(t *testing.T, dir string, noIgnore bool) SearchOutcome {
	t.Helper()
	e := newTestEngine(dir)
	t.Cleanup(func() { _ = e.Close() })
	e.ripgrepAvailable = false

	out, err := e.SearchFiles(context.Background(), SearchOptions{
		Path:           dir,
		Pattern:        "needle",
		CaseSensitive:  true,
		IncludeContent: true,
		NoIgnore:       noIgnore,
		MaxResults:     200,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestSearchFiles_HiddenBreakdownSplitsReasons verifies that every skip
// reason lands in its own bucket.
func TestSearchFiles_HiddenBreakdownSplitsReasons(t *testing.T) {
	dir := hiddenFixture(t)
	out := searchHiddenFixture(t, dir, false)

	if out.Hidden.Ignored < 1 {
		t.Errorf("ignored bucket: got %d, want >= 1 (ignored.txt matches .gitignore)", out.Hidden.Ignored)
	}
	if out.Hidden.Secret < 1 {
		t.Errorf("secret bucket: got %d, want >= 1 (.env is a secret path)", out.Hidden.Secret)
	}
	if out.Hidden.BuildDir < 1 {
		t.Errorf("build_dir bucket: got %d, want >= 1 (node_modules is a build dir)", out.Hidden.BuildDir)
	}
	if out.HiddenCount != out.Hidden.Total() {
		t.Errorf("hidden_count %d != breakdown total %d", out.HiddenCount, out.Hidden.Total())
	}
}

// TestSearchFiles_HiddenBreakdownNoIgnoreKeepsSecretAndBuildDir pins the
// behaviour the old schema description denied: no_ignore:true only turns off
// the ignore rules, so the secret and build_dir buckets stay non-zero.
func TestSearchFiles_HiddenBreakdownNoIgnoreKeepsSecretAndBuildDir(t *testing.T) {
	dir := hiddenFixture(t)
	out := searchHiddenFixture(t, dir, true)

	if out.Hidden.Ignored != 0 {
		t.Errorf("ignored bucket must be 0 with no_ignore:true, got %d", out.Hidden.Ignored)
	}
	if out.Hidden.Secret == 0 {
		t.Errorf("secret bucket must stay > 0 with no_ignore:true (secrets are never searched)")
	}
	if out.Hidden.BuildDir == 0 {
		t.Errorf("build_dir bucket must stay > 0 with no_ignore:true (build dirs are always skipped)")
	}
	if out.HiddenCount != out.Hidden.Total() {
		t.Errorf("hidden_count %d != breakdown total %d", out.HiddenCount, out.Hidden.Total())
	}
}

// TestHiddenBreakdown_TotalAndAdd verifies the counter itself.
func TestHiddenBreakdown_TotalAndAdd(t *testing.T) {
	var h HiddenBreakdown
	h.Add(SkipReasonIgnored)
	h.Add(SkipReasonIgnored)
	h.Add(SkipReasonSecret)
	h.Add(SkipReasonBuildDir)
	h.Add(SkipReasonNone) // unknown reasons are not counted

	if h.Ignored != 2 || h.Secret != 1 || h.BuildDir != 1 {
		t.Errorf("breakdown: got %+v, want ignored=2 secret=1 build_dir=1", h)
	}
	if h.Total() != 4 {
		t.Errorf("total: got %d, want 4", h.Total())
	}

	m := h.Map()
	for _, k := range []string{"ignored", "secret", "build_dir"} {
		if _, ok := m[k]; !ok {
			t.Errorf("map is missing the %q key: %+v", k, m)
		}
	}
}
