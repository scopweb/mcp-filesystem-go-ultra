package mcpserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mcp/filesystem-ultra/core"
)

func TestReadFile_TextBlockHasAbsoluteLineNumbers(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)
	path := filepath.Join(dir, "n.go")
	var b strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}
	res := callReadFile(t, reg, map[string]interface{}{
		"path": path, "start_line": float64(40), "end_line": float64(42),
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	text := resultText(t, res)
	for _, n := range []int{40, 41, 42} {
		want := fmt.Sprintf("%6d\tline %d", n, n)
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in text block:\n%s", want, text)
		}
	}
	if strings.Contains(text, "line 39") || strings.Contains(strings.Split(text, "\n\n[Lines ")[0], "line 43") {
		t.Fatalf("range leaked:\n%s", text)
	}
	m := res.StructuredContent.(map[string]any)
	raw := asString(m["content"])
	if strings.Contains(raw, "\tline ") {
		t.Fatalf("structured content gained a prefix: %q", raw)
	}
	if !strings.Contains(raw, "line 40\nline 41\nline 42") && !strings.Contains(raw, "line 40\r\nline 41") {
		t.Fatalf("raw body lost lines: %q", raw)
	}
	full := callReadFile(t, reg, map[string]interface{}{"path": path})
	ranged := callReadFile(t, reg, map[string]interface{}{"path": path, "start_line": float64(1), "end_line": float64(1)})
	fh := asString(full.StructuredContent.(map[string]any)["content_hash"])
	rh := asString(ranged.StructuredContent.(map[string]any)["content_hash"])
	if fh == "" || fh != rh {
		t.Fatalf("hash must stay the full-file snapshot: full=%s range=%s", fh, rh)
	}
	off := callReadFile(t, reg, map[string]interface{}{
		"path": path, "start_line": float64(40), "end_line": float64(40), "line_numbers": false,
	})
	offText := resultText(t, off)
	if strings.Contains(offText, "\tline 40") {
		t.Fatalf("line_numbers:false still prefixed:\n%s", offText)
	}
	if !strings.Contains(offText, "line 40") {
		t.Fatalf("line_numbers:false dropped the body:\n%s", offText)
	}
}

func TestSearchFiles_GroupedPathOnce(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	path := filepath.Join(dir, "File.cs")
	body := "alpha\nhit one\nbeta\nhit two\nhit three\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	res := callPatchTool(t, reg, "search_files", map[string]any{
		"path": dir, "pattern": "hit", "include_content": true,
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	text := resultText(t, res)
	if strings.Count(text, path) != 1 {
		t.Fatalf("path repeated %d times in text block:\n%s", strings.Count(text, path), text)
	}
	if !strings.Contains(text, "  2:hit one") || !strings.Contains(text, "  4:hit two") || !strings.Contains(text, "  5:hit three") {
		t.Fatalf("grouped lines missing:\n%s", text)
	}
	m := res.StructuredContent.(map[string]any)
	groups := e5Maps(m["matches"])
	if len(groups) != 1 || asString(groups[0]["path"]) == "" {
		t.Fatalf("expected one path group: %#v", m["matches"])
	}
	hits := e5Maps(groups[0]["hits"])
	if len(hits) != 3 {
		t.Fatalf("hits %#v", groups[0])
	}
	if _, ok := hits[0]["path"]; ok {
		t.Fatal("structured hit repeated the path")
	}
}

func TestResponseModeHintOnceOnAllowedDirectories(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	reg.engine.GetConfig().ResponseMode = core.ResponseModeStructured
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("alpha\n"), 0644); err != nil {
		t.Fatal(err)
	}
	read := callPatchTool(t, reg, "read_file", map[string]any{"path": path})
	if strings.Contains(resultText(t, read), "--response-mode=compat") {
		t.Fatalf("read repeated the compat hint:\n%s", resultText(t, read))
	}
	allowed := callListAllowed(t, reg, nil)
	if !strings.Contains(resultText(t, allowed), "--response-mode=compat") {
		t.Fatalf("list_allowed_directories lost the one-time hint:\n%s", resultText(t, allowed))
	}
	msg := asString(allowed.StructuredContent.(map[string]any)["message"])
	if !strings.Contains(msg, "--response-mode=compat") {
		t.Fatalf("structured message lost the one-time hint: %s", msg)
	}
}
