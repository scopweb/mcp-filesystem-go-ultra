package mcpserver

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearch_OmittedIncludeContentSearchesContent(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("alpha hidden-token beta\n"), 0644); err != nil {
		t.Fatal(err)
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "hidden-token",
	})
	text := resultText(t, res)
	if res.IsError {
		t.Fatal(text)
	}
	if !strings.Contains(text, "hidden-token") || strings.Contains(text, "nombres de fichero") {
		t.Fatalf("omitted include_content must search content, got:\n%s", text)
	}

	names := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "hidden-token", "include_content": false,
	})
	nameText := resultText(t, names)
	if !strings.Contains(nameText, "nombres de fichero") {
		t.Fatalf("explicit false must stay filename-only, got:\n%s", nameText)
	}
}

func TestSearch_CompactHonorsMaxResultsOverHidden20(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	reg.engine.GetConfig().CompactMode = true
	for i := 1; i <= 25; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("needle %d\n", i)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "needle", "include_content": true, "max_results": float64(25),
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	text := resultText(t, res)
	if strings.Contains(text, "first 20") {
		t.Fatalf("hidden 20 cap still present:\n%s", text)
	}
	m, _ := res.StructuredContent.(map[string]any)
	hits := e5Maps(m["matches"])
	if len(hits) != 25 {
		t.Fatalf("want 25 matches, got %d text=%s", len(hits), text)
	}
}

func TestSearch_PaginationNoDupNoGap(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	for i := 1; i <= 12; i++ {
		p := filepath.Join(dir, fmt.Sprintf("p%02d.txt", i))
		if err := os.WriteFile(p, []byte("token\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	page1 := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "token", "include_content": true, "max_results": float64(5),
	})
	m1, _ := page1.StructuredContent.(map[string]any)
	if m1["truncated"] != true {
		t.Fatalf("page1 should truncate: %#v", m1)
	}
	hits1 := e5Maps(m1["matches"])
	if len(hits1) != 5 {
		t.Fatalf("page1 len=%d", len(hits1))
	}
	cont, ok := m1["continuation"].(map[string]any)
	if !ok {
		t.Fatalf("continuation type %T value %#v", m1["continuation"], m1["continuation"])
	}
	if !integralEquals(cont["next_offset"], 5) {
		t.Fatalf("next_offset=%v (%T)", cont["next_offset"], cont["next_offset"])
	}
	if !integralEquals(cont["max_results"], 5) {
		t.Fatalf("max_results=%v", cont["max_results"])
	}
	hint, _ := cont["hint"].(string)
	if !strings.Contains(hint, "offset:5") {
		t.Fatalf("hint: %s", hint)
	}
	if !strings.Contains(resultText(t, page1), "offset:5") {
		t.Fatalf("text lost the readable continuation:\n%s", resultText(t, page1))
	}
	page2 := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "token", "include_content": true, "max_results": float64(5), "offset": float64(5),
	})
	m2, _ := page2.StructuredContent.(map[string]any)
	hits2 := e5Maps(m2["matches"])
	if len(hits2) != 5 {
		t.Fatalf("page2 len=%d", len(hits2))
	}
	page3 := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "token", "include_content": true, "max_results": float64(5), "offset": float64(10),
	})
	m3, _ := page3.StructuredContent.(map[string]any)
	hits3 := e5Maps(m3["matches"])
	if len(hits3) != 2 {
		t.Fatalf("page3 len=%d", len(hits3))
	}
	seen := map[string]bool{}
	for _, group := range [][]map[string]any{hits1, hits2, hits3} {
		for _, h := range group {
			p, _ := h["path"].(string)
			if seen[p] {
				t.Fatalf("duplicate %s", p)
			}
			seen[p] = true
		}
	}
	if len(seen) != 12 {
		t.Fatalf("got %d unique, want 12", len(seen))
	}
}

func TestSearch_ManyHitsOneFile(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "hit line %d\n", i)
	}
	p := filepath.Join(dir, "one.txt")
	if err := os.WriteFile(p, []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "hit line", "include_content": true, "max_results": float64(10),
	})
	m, _ := res.StructuredContent.(map[string]any)
	groups := e5Maps(m["matches"])
	if len(groups) != 1 {
		t.Fatalf("expected one path group, got %d: %#v", len(groups), m["matches"])
	}
	if len(e5Maps(groups[0]["hits"])) != 10 {
		t.Fatalf("page hits: %#v", groups[0])
	}
	if _, repeated := e5Maps(groups[0]["hits"])[0]["path"]; repeated {
		t.Fatal("path repeated on each hit")
	}
	if m["truncated"] != true {
		t.Fatal("expected truncated")
	}
}

func TestSearch_IncludeContextNumbered(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	p := filepath.Join(dir, "c.txt")
	if err := os.WriteFile(p, []byte("a\nTARGET\nb\n"), 0644); err != nil {
		t.Fatal(err)
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "TARGET", "include_content": true, "include_context": true, "context_lines": float64(1),
		"output_format": "text",
	})
	text := resultText(t, res)
	if !strings.Contains(text, ">2 |") && !strings.Contains(text, ">2|") {
		if !strings.Contains(text, "2 |") {
			t.Fatalf("expected numbered match line:\n%s", text)
		}
	}
}

func TestSearch_OmittedMaxResultsPagesAt40(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	for i := 1; i <= 50; i++ {
		p := filepath.Join(dir, fmt.Sprintf("o%02d.txt", i))
		if err := os.WriteFile(p, []byte("page-needle\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "page-needle", "include_content": true,
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	m, _ := res.StructuredContent.(map[string]any)
	if len(e5Maps(m["matches"])) != 40 {
		t.Fatalf("omitted page=%d", len(e5Maps(m["matches"])))
	}
	if m["truncated"] != true {
		t.Fatal("omitted page should truncate")
	}
	cont, ok := m["continuation"].(map[string]any)
	if !ok {
		t.Fatalf("continuation %#v", m["continuation"])
	}
	if !integralEquals(cont["next_offset"], 40) || !integralEquals(cont["max_results"], 40) {
		t.Fatalf("continuation=%v", cont)
	}
}

func TestSearch_ExplicitMaxResultsHonored(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	for i := 1; i <= 50; i++ {
		p := filepath.Join(dir, fmt.Sprintf("e%02d.txt", i))
		if err := os.WriteFile(p, []byte("explicit-needle\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "explicit-needle", "include_content": true, "max_results": float64(200),
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	m, _ := res.StructuredContent.(map[string]any)
	if len(e5Maps(m["matches"])) != 50 {
		t.Fatalf("explicit 200 got %d", len(e5Maps(m["matches"])))
	}
	if m["truncated"] == true {
		t.Fatal("50 hits with max_results 200 must not truncate")
	}
}

func TestSearch_MaxResultsAboveCeilingCuts(t *testing.T) {
	dir := t.TempDir()
	reg := newHelpTestRegistry(t, dir)
	reg.engine.GetConfig().MaxSearchResults = 10
	for i := 1; i <= 15; i++ {
		p := filepath.Join(dir, fmt.Sprintf("c%02d.txt", i))
		if err := os.WriteFile(p, []byte("ceiling-needle\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	res := callNamed(t, reg, context.Background(), "search_files", map[string]interface{}{
		"path": dir, "pattern": "ceiling-needle", "include_content": true, "max_results": float64(200),
	})
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	m, _ := res.StructuredContent.(map[string]any)
	if len(e5Maps(m["matches"])) != 10 {
		t.Fatalf("ceiling cut got %d", len(e5Maps(m["matches"])))
	}
	if m["truncated"] != true {
		t.Fatal("expected truncated at ceiling")
	}
	cont, _ := m["continuation"].(map[string]any)
	if !integralEquals(cont["max_results"], 10) {
		t.Fatalf("continuation=%v", cont)
	}
}

func integralEquals(v any, want int) bool {
	switch n := v.(type) {
	case int:
		return n == want
	case int64:
		return int(n) == want
	case float64:
		return n == float64(want) && n == math.Trunc(n)
	default:
		return false
	}
}
