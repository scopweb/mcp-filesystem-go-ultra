package core

import (
	"fmt"
	"strings"
	"testing"
)

func TestEditMissHint_LineNumberPrefix(t *testing.T) {
	content := "alpha\nbeta\n"
	old := fmt.Sprintf("%6d\t%s\n%6d\t%s\n", 1, "alpha", 2, "beta")
	hint := EditMissHint(content, old)
	if !strings.Contains(hint, "line numbers") {
		t.Fatalf("hint = %q", hint)
	}
}

func TestEditMissHint_CompactLineNumberPrefix(t *testing.T) {
	content := "alpha\nbeta\n"
	old := "1 alpha\n2 beta\n"
	hint := EditMissHint(content, old)
	if !strings.Contains(hint, "line numbers") {
		t.Fatalf("hint = %q", hint)
	}
}

func TestEditMissHint_EscapedQuotes(t *testing.T) {
	content := "say \"hi\""
	old := strings.ReplaceAll(content, "\"", "\\\"")
	hint := EditMissHint(content, old)
	if !strings.Contains(hint, "escaped quotes") {
		t.Fatalf("hint = %q old=%q", hint, old)
	}
}

func TestEditMissHint_NoFalsePositive(t *testing.T) {
	if hint := EditMissHint("alpha", "missing"); hint != "" {
		t.Fatalf("hint = %q", hint)
	}
	if hint := EditMissHint("alpha", "alpha"); hint != "" {
		t.Fatalf("exact match hinted: %q", hint)
	}
}
