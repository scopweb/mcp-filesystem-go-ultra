package mcpserver

// Regression tests for issue #31 — search_files published a single
// hidden_count whose documented meaning ("entries skipped by .gitignore/
// .cursorignore/.fsultraignore, 0 when no_ignore:true") did not match the
// implementation: secret paths and the hardcoded build/cache directories
// were counted too, and those two are skipped in every mode.
//
// The payload now publishes hidden_breakdown: {ignored, secret, build_dir}.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mcp/filesystem-ultra/core"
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

// TestSearchFiles_StructuredHiddenBreakdown verifies that the structured
// payload splits the skipped entries by reason and that hidden_count stays
// the total.
func TestSearchFiles_StructuredHiddenBreakdown(t *testing.T) {
	dir := t.TempDir()
	writeHiddenFixture(t, dir, ".gitignore", "ignored.txt\n")
	writeHiddenFixture(t, dir, "ignored.txt", "needle\n")
	writeHiddenFixture(t, dir, ".env", "needle\n")
	writeHiddenFixture(t, dir, "node_modules/pkg/index.js", "needle\n")
	writeHiddenFixture(t, dir, "main.txt", "needle\n")

	reg := buildEditRegistry(t, dir, false)
	registerSearchTools(reg)

	// A filename search always uses the native walk, so the breakdown is
	// deterministic (the ripgrep backend applies its own exclusions).
	res := callToolSweep(t, reg, "search_files", map[string]any{
		"path":            dir,
		"pattern":         "*.txt",
		"include_content": false,
	})
	payload := structuredPayload(t, res)

	raw, ok := payload["hidden_breakdown"].(map[string]any)
	if !ok {
		t.Fatalf("hidden_breakdown missing from the payload: %+v", payload)
	}
	for _, key := range []string{"ignored", "secret", "build_dir"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("hidden_breakdown is missing the %q key: %+v", key, raw)
		}
	}

	ignored, _ := raw["ignored"].(int)
	secret, _ := raw["secret"].(int)
	buildDir, _ := raw["build_dir"].(int)
	if ignored < 1 {
		t.Errorf("ignored: got %d, want >= 1 (ignored.txt matches .gitignore)", ignored)
	}
	if secret < 1 {
		t.Errorf("secret: got %d, want >= 1 (.env is a secret path)", secret)
	}
	if buildDir < 1 {
		t.Errorf("build_dir: got %d, want >= 1 (node_modules is a build dir)", buildDir)
	}

	hiddenCount, _ := payload["hidden_count"].(int)
	if hiddenCount != ignored+secret+buildDir {
		t.Errorf("hidden_count %d != breakdown total %d", hiddenCount, ignored+secret+buildDir)
	}
}

func TestSearchStructured_OmitsZeroHiddenBreakdown(t *testing.T) {
	got := searchStructured("text", map[string]any{"path": "x"}, nil, 0, false, 0, core.HiddenBreakdown{})
	if _, ok := got["hidden_breakdown"]; ok {
		t.Fatalf("zero breakdown must be omitted, got %#v", got["hidden_breakdown"])
	}
	if got["hidden_count"] != 0 {
		t.Fatalf("hidden_count = %v, want 0", got["hidden_count"])
	}
}

func TestSearchStructured_PublishesNonZeroHiddenBreakdown(t *testing.T) {
	got := searchStructured("text", nil, nil, 0, false, 1, core.HiddenBreakdown{Ignored: 1})
	raw, ok := got["hidden_breakdown"].(map[string]any)
	if !ok {
		t.Fatal("non-zero breakdown must be published")
	}
	if raw["ignored"] != 1 || raw["secret"] != 0 || raw["build_dir"] != 0 {
		t.Fatalf("breakdown = %#v", raw)
	}
}

func TestSearchFiles_StructuredOmitsZeroHiddenBreakdown(t *testing.T) {
	dir := t.TempDir()
	writeHiddenFixture(t, dir, "visible-needle.txt", "needle\n")

	reg := buildEditRegistry(t, dir, false)
	registerSearchTools(reg)
	res := callToolSweep(t, reg, "search_files", map[string]any{
		"path":            dir,
		"pattern":         "visible-needle.txt",
		"include_content": false,
		"no_ignore":       true,
	})
	payload := structuredPayload(t, res)
	if _, ok := payload["hidden_breakdown"]; ok {
		t.Fatalf("zero breakdown must be omitted: %+v", payload["hidden_breakdown"])
	}
	if payload["hidden_count"] != 0 {
		t.Fatalf("hidden_count = %v, want 0", payload["hidden_count"])
	}
}
