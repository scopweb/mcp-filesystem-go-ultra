package core

// Regression tests for issue #31 — the edit risk notice overstated small
// edits.
//
// The metric was the SCOPE of the region the edit examined:
// max(|oldText|, |newText|) × occurrences. That is an upper bound on what an
// edit can touch, but it over-weights the region: replacing 3 lines inside an
// 18-line old_text reported 18 lines as changed, so a targeted edit on a
// 39-line file was announced as a ~47% "large edit" and carried a verify
// hint, even though the net change was 3 lines.
//
// The honest metric is the DIFF between old_text and new_text: the bytes and
// lines that actually differ.

import (
	"strings"
	"testing"
)

// TestMeasureChange_DiffNotScope is the core of the fix: the measured
// footprint must follow what differs, not how much text was quoted.
func TestMeasureChange_DiffNotScope(t *testing.T) {
	// 18 lines where only the middle 3 differ.
	oldLines := []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9",
		"b1", "b2", "b3", "b4", "b5", "b6", "b7", "b8", "b9"}
	newLines := append([]string{}, oldLines...)
	newLines[9] = "X1"
	newLines[10] = "X2"
	newLines[11] = "X3"

	oldText := strings.Join(oldLines, "\n")
	newText := strings.Join(newLines, "\n")

	fp := MeasureChange(oldText, newText)
	if !fp.Exact {
		t.Fatal("small payload must be diffed exactly")
	}
	if fp.Lines != 3 {
		t.Errorf("changed lines: got %d, want 3 (only the 3 differing lines count)", fp.Lines)
	}
	if fp.RemovedLines != 3 || fp.AddedLines != 3 {
		t.Errorf("per-side lines: got -%d/+%d, want -3/+3", fp.RemovedLines, fp.AddedLines)
	}
	// The byte count is measured on the ORIGINAL text: the 3 removed lines
	// are "b1\n", "b2\n", "b3\n" → 3 bytes each → 9. The line terminator
	// belongs to the line it ends.
	if fp.Bytes != 9 {
		t.Errorf("changed bytes: got %d, want 9", fp.Bytes)
	}
}

// TestMeasureChange_IdenticalIsFree verifies that quoting a big region
// without changing it measures zero.
func TestMeasureChange_IdenticalIsFree(t *testing.T) {
	text := strings.Repeat("same line\n", 40)
	fp := MeasureChange(text, text)
	if fp.Bytes != 0 || fp.Lines != 0 {
		t.Errorf("identical text must measure 0, got %d bytes / %d lines", fp.Bytes, fp.Lines)
	}
}

// TestMeasureChange_FullRewriteIsNotUnderstated is the guard in the other
// direction: a real rewrite must still measure its whole size.
func TestMeasureChange_FullRewriteIsNotUnderstated(t *testing.T) {
	oldText := strings.Repeat("line-of-text\n", 48)
	newText := strings.Repeat("replaced-ok\n", 48)
	fp := MeasureChange(oldText, newText)
	if fp.Lines != 48 {
		t.Errorf("changed lines: got %d, want 48", fp.Lines)
	}
	if fp.Bytes != int64(len(oldText)) {
		t.Errorf("changed bytes: got %d, want %d (the whole old side)", fp.Bytes, len(oldText))
	}
}

// TestCalculateChangeImpact_SmallEditInsideBigRegion is the reported case:
// a 3-line change inside a 21-line old_text on a 39-line file used to be
// reported as ~56% "large edit" with a verify hint. The honest number is
// the 3 lines that really changed.
func TestCalculateChangeImpact_SmallEditInsideBigRegion(t *testing.T) {
	thresholds := DefaultRiskThresholds()

	// 39 lines: 18 context lines, 3 target lines, 18 filler lines.
	context := strings.Repeat("context line\n", 18)
	target := "target one\ntarget two\ntarget three\n"
	filler := strings.Repeat("filler line\n", 18)
	content := context + target + filler

	// The edit quotes the 21-line block that contains the 3 target lines.
	oldText := context + target
	newText := context + "target uno\ntarget dos\ntarget tres\n"

	// Fixture sanity: the old text really occurs in the file, once.
	if got := strings.Count(content, oldText); got != 1 {
		t.Fatalf("fixture sanity: old_text occurs %d times in the content, want 1", got)
	}
	// The old scope metric (max(|old|,|new|)) would report this as a big edit.
	scopePct := float64(len(oldText)) / float64(len(content)) * 100
	if scopePct < 40 {
		t.Fatalf("fixture sanity: the old scope metric must be well above 40%%, got %.1f%%", scopePct)
	}

	impact := CalculateChangeImpact(content, oldText, newText, thresholds)

	// The honest metric: only the 3 lines that differ.
	// "target one\n" (11) + "target two\n" (11) + "target three\n" (13) = 35.
	if impact.CharactersChanged != 35 {
		t.Errorf("characters changed: got %d, want 33 (the 3 changed lines), not the whole quoted region (%d)",
			impact.CharactersChanged, len(oldText))
	}
	if impact.ChangePercentage >= noticeMinPercent {
		t.Errorf("change percentage: got %.1f%%, want below the %.0f%% visibility threshold",
			impact.ChangePercentage, noticeMinPercent)
	}
	if impact.RiskLevel != "low" {
		t.Errorf("risk level: got %q, want low for a 3-line change", impact.RiskLevel)
	}
	if notice := impact.FormatRiskNotice("backup-1"); notice != "" {
		t.Errorf("a 3-line change must not emit a risk notice, got: %q", notice)
	}
}

// TestCalculateChangeImpact_RealChangeStillNotices is the guard in the other
// direction: a real 25% rewrite must still be reported.
func TestCalculateChangeImpact_RealChangeStillNotices(t *testing.T) {
	thresholds := DefaultRiskThresholds()

	// 100 lines: 75 untouched + 25 rewritten.
	// content = 75×"keep line\n" (10 bytes) + 25×"old body\n" (9 bytes) = 975 bytes.
	// The 25 rewritten lines are 225 bytes → 225/975 ≈ 23%.
	content := strings.Repeat("keep line\n", 75) + strings.Repeat("old body\n", 25)
	oldText := strings.Repeat("old body\n", 25)
	newText := strings.Repeat("new body\n", 25)

	if got := strings.Count(content, oldText); got != 1 {
		t.Fatalf("fixture sanity: old_text occurs %d times in the content, want 1", got)
	}

	impact := CalculateChangeImpact(content, oldText, newText, thresholds)

	if impact.ChangePercentage < 20 || impact.ChangePercentage > 30 {
		t.Errorf("change percentage: got %.1f%%, want ~23%%", impact.ChangePercentage)
	}
	if impact.RiskLevel != "medium" {
		t.Errorf("risk level: got %q, want medium for a 23%% rewrite", impact.RiskLevel)
	}
	notice := impact.FormatRiskNotice("backup-2")
	if notice == "" {
		t.Fatal("a 23% rewrite must still emit a notice")
	}
	if !strings.Contains(notice, "23% of file") {
		t.Errorf("notice must report the measured 23%%, got: %q", notice)
	}
	if strings.Contains(notice, "verify with") {
		t.Errorf("a 23%% change must not carry the verify hint: %q", notice)
	}
}
