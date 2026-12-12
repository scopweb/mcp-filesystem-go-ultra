package mcpserver

// Integration tests for read_file with start_line/end_line (range mode).
// Exercises the MCP handler path in tools_core.go → ReadFileRange.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func callReadFile(t *testing.T, reg *toolRegistry, params map[string]interface{}) *mcp.CallToolResult {
	t.Helper()
	req := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      "read_file",
			Arguments: params,
		},
	}
	result, err := reg.readFileHandler(context.Background(), req)
	if err != nil {
		t.Fatalf("read_file handler error: %v", err)
	}
	return result
}

func TestReadFileHandler_StartEndLine_FooterAndContent(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)

	const totalLines = 200
	path := filepath.Join(dir, "range_handler.go")
	var b strings.Builder
	for i := 1; i <= totalLines; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	original := b.String()
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	result := callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(15),
		"end_line":   float64(50),
	})
	if result.IsError {
		t.Fatalf("read_file returned error: %v", result.Content)
	}
	text := resultText(t, result)

	body := text
	if idx := strings.Index(text, "\n\n[Lines "); idx >= 0 {
		body = text[:idx]
	}
	hasLine := func(n int) bool {
		return regexp.MustCompile(fmt.Sprintf(`(?m)^(?:\d+ |[ ]*\d+\t)?line %d$`, n)).MatchString(body)
	}
	for _, n := range []int{15, 50} {
		if !hasLine(n) {
			t.Fatalf("response must include line %d, got body tail:\n%s", n, body[max(0, len(body)-300):])
		}
	}
	for _, n := range []int{14, 51} {
		if hasLine(n) {
			t.Fatalf("response must not include line %d outside requested range", n)
		}
	}

	wantTotal := fmt.Sprintf("of %d total lines", totalLines)
	if !strings.Contains(text, wantTotal) {
		t.Fatalf("footer must report real total %q\n--- tail ---\n%s", wantTotal, text[len(text)-200:])
	}
	if strings.Contains(text, "read more") || strings.Contains(text, "start_line=51") {
		t.Fatalf("completed range must not suggest continuation\n%s", text[len(text)-200:])
	}
	m, _ := result.StructuredContent.(map[string]any)
	if m["truncated"] != false || m["status"] != statusOK || m["continuation"] != nil {
		t.Fatalf("completed range structured: %#v", m)
	}

	// Range mode must not append content_hash (only full reads do).
	if strings.Contains(text, "content_hash:") {
		t.Fatal("range read must not append content_hash footer")
	}
}

func TestReadFileHandler_StartEndLine_DoesNotTruncateFile(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)

	path := filepath.Join(dir, "no_truncate.go")
	var b strings.Builder
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "content line %d with payload\n", i)
	}
	original := b.String()
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	result := callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(40),
		"end_line":   float64(50),
	})
	if result.IsError {
		t.Fatalf("read_file returned error: %v", result.Content)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatal("read_file range mode must not modify the file on disk")
	}
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("file size changed: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}
}

func TestReadFileHandler_TailAutoCutsLongLines(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)
	path := filepath.Join(dir, "app.log")
	long := strings.Repeat("A", 500)
	if err := os.WriteFile(path, []byte(long), 0644); err != nil {
		t.Fatal(err)
	}

	result := callReadFile(t, reg, map[string]interface{}{
		"path":      path,
		"mode":      "tail",
		"max_lines": float64(1),
	})
	if result.IsError {
		t.Fatalf("read_file error: %v", result.Content)
	}
	text := resultText(t, result)
	if strings.Contains(text, long) {
		t.Fatal("tail must auto-cut lines to 300 chars")
	}
	first := strings.SplitN(text, "\n", 2)[0]
	if i := strings.IndexByte(first, '\t'); i >= 0 {
		first = first[i+1:]
	} else if sp := strings.IndexByte(first, ' '); sp > 0 && sp <= 7 {
		digits := true
		for _, r := range first[:sp] {
			if r < '0' || r > '9' {
				digits = false
				break
			}
		}
		if digits {
			first = first[sp+1:]
		}
	}
	first = strings.TrimRight(first, "\r")
	runes := []rune(first)
	if len(runes) != 301 || runes[300] != '…' {
		t.Fatalf("expected 300 runes + ellipsis, got len=%d first=%q", len(runes), first[:min(len(first), 40)])
	}
	if !strings.Contains(text, "max_line_length=300") {
		t.Fatalf("expected auto-cut footer, got:\n%s", text)
	}
}

func TestReadFileHandler_MaxLineLengthExplicitAndDisable(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)
	path := filepath.Join(dir, "app.log")
	long := strings.Repeat("B", 200)
	if err := os.WriteFile(path, []byte(long), 0644); err != nil {
		t.Fatal(err)
	}

	cut := callReadFile(t, reg, map[string]interface{}{
		"path":            path,
		"mode":            "tail",
		"max_lines":       float64(1),
		"max_line_length": float64(40),
	})
	cutText := resultText(t, cut)
	if !strings.Contains(cutText, "max_line_length=40") {
		t.Fatalf("explicit cut missing: %s", cutText)
	}

	raw := callReadFile(t, reg, map[string]interface{}{
		"path":            path,
		"mode":            "tail",
		"max_lines":       float64(1),
		"max_line_length": float64(0),
	})
	rawText := resultText(t, raw)
	if !strings.Contains(rawText, long) {
		t.Fatalf("max_line_length=0 must disable cut, got:\n%s", rawText)
	}
	if strings.Contains(rawText, "max_line_length=") {
		t.Fatalf("disabled cut must not add footer, got:\n%s", rawText)
	}
}

// TestReadFileHandler_StartLineMaxLinesCount covers the offset+count
// alternative to start_line/end_line: start_line + max_lines (no end_line)
// mirrors Claude Code's own Read tool (offset/limit) for agents that treat
// "end_line" as a line count instead of an absolute line number — the
// mistake that used to produce an inverted-range error.
func TestReadFileHandler_StartLineMaxLinesCount(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)

	const totalLines = 200
	path := filepath.Join(dir, "range_count.go")
	var b strings.Builder
	for i := 1; i <= totalLines; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}

	// start_line:15, max_lines:36 must equal start_line:15, end_line:50
	// (36 lines: 15..50 inclusive).
	countResult := callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(15),
		"max_lines":  float64(36),
	})
	if countResult.IsError {
		t.Fatalf("read_file (start_line+max_lines) returned error: %v", countResult.Content)
	}
	absResult := callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(15),
		"end_line":   float64(50),
	})
	if absResult.IsError {
		t.Fatalf("read_file (start_line+end_line) returned error: %v", absResult.Content)
	}
	if resultText(t, countResult) != resultText(t, absResult) {
		t.Fatalf("start_line+max_lines must produce the same body as the equivalent start_line+end_line\ncount:\n%s\nabs:\n%s",
			resultText(t, countResult), resultText(t, absResult))
	}

	// The previously-reported failure mode: start_line:628-style large offset
	// with a small max_lines count must NOT hit the inverted-range error.
	small := callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(160),
		"max_lines":  float64(30),
	})
	if small.IsError {
		t.Fatalf("start_line:160, max_lines:30 must not error: %v", small.Content)
	}
	text := resultText(t, small)
	for _, n := range []int{160, 189} {
		if !regexp.MustCompile(fmt.Sprintf(`(?m)^(?:\d+ |[ ]*\d+\t)?line %d$`, n)).MatchString(text) {
			t.Fatalf("expected line %d in body:\n%s", n, text)
		}
	}
	if regexp.MustCompile(`(?m)^(?:\d+ |[ ]*\d+\t)?line 190$`).MatchString(strings.SplitN(text, "\n\n[Lines ", 2)[0]) {
		t.Fatalf("start_line:160, max_lines:30 must stop at line 189, got line 190 in body:\n%s", text)
	}
}

func TestReadFileHandler_FullAndRangeDoNotAutoCut(t *testing.T) {
	dir := t.TempDir()
	reg := buildEditRegistry(t, dir, false)
	path := filepath.Join(dir, "wide.go")
	long := strings.Repeat("C", 400)
	if err := os.WriteFile(path, []byte(long+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	full := resultText(t, callReadFile(t, reg, map[string]interface{}{"path": path}))
	if !strings.Contains(full, long) {
		t.Fatal("full read must not auto-cut (edit_file needs exact text)")
	}

	ranged := resultText(t, callReadFile(t, reg, map[string]interface{}{
		"path":       path,
		"start_line": float64(1),
		"end_line":   float64(1),
	}))
	if !strings.Contains(ranged, long) {
		t.Fatal("range read must not auto-cut")
	}
}
