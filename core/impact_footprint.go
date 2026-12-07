package core

// Honest change footprint — the size of a change measured by what actually
// differs, not by how much text the edit examined.
//
// History (issue #31, same family as #21):
//
//	#21 replaced the double-counting formula (oldLen + newLen) × occurrences
//	with the "honest scope" max(|oldText|, |newText|) × occurrences. That is
//	a correct UPPER BOUND on the bytes an edit can touch, but it still
//	over-weights the region examined: replacing 3 lines inside an 18-line
//	old_text reported 18 lines as changed, so a targeted edit on a 39-line
//	file was announced as a ~47% "large edit" and carried a verify hint.
//
// The honest number is the DIFF between old_text and new_text: the bytes that
//	actually differ. The LCS engine in diff.go already computes it, and
//	identical lines are free. The scope bound is kept only as the fallback
//	for payloads too large to diff (it over-reports, which is the safe
//	direction for a risk signal).

// maxFootprintDiffCells bounds the O(m*n) DP matrix of the footprint diff.
// 1M cells ≈ 8 MB transient — plenty for real edit payloads (a payload of
// 1000×1000 lines is already pathological). Above the bound the caller keeps
// the scope upper bound.
const maxFootprintDiffCells = 1_000_000

// ChangeFootprint is the measured size of one replacement.
type ChangeFootprint struct {
	// Bytes is the honest byte count: max(bytesRemoved, bytesAdded),
	// measured on the original strings (line terminators included).
	Bytes int64
	// Lines is the size of the affected region in lines:
	// max(linesRemoved, linesAdded).
	Lines int
	// RemovedBytes / AddedBytes are the raw per-side byte counts.
	RemovedBytes int64
	AddedBytes   int64
	// RemovedLines / AddedLines are the raw per-side line counts.
	RemovedLines int
	AddedLines   int
	// Exact is false when the diff was skipped (payload too large) and the
	// scope upper bound was used instead.
	Exact bool
}

// scopeFootprint is the fallback: the region the edit examines, which is an
// upper bound on what it can change.
func scopeFootprint(oldText, newText string) ChangeFootprint {
	perOccurrence := len(oldText)
	if len(newText) > perOccurrence {
		perOccurrence = len(newText)
	}
	return ChangeFootprint{
		Bytes:        int64(perOccurrence),
		Lines:        max(textLines(oldText), textLines(newText)),
		RemovedBytes: int64(len(oldText)),
		AddedBytes:   int64(len(newText)),
		RemovedLines: textLines(oldText),
		AddedLines:   textLines(newText),
		Exact:        false,
	}
}

// MeasureChange computes the honest footprint of replacing oldText with
// newText: the bytes and lines that actually differ.
//
// Line endings are normalized first (same rule as CalculateChangeImpact) so
// a CRLF file and an LF payload are compared on equal terms.
func MeasureChange(oldText, newText string) ChangeFootprint {
	oldText = normalizeLineEndings(oldText)
	newText = normalizeLineEndings(newText)

	if oldText == newText {
		return ChangeFootprint{Exact: true}
	}

	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	if len(oldLines)*len(newLines) > maxFootprintDiffCells {
		return scopeFootprint(oldText, newText)
	}

	oldLens := lineByteLengths(oldText)
	newLens := lineByteLengths(newText)

	var removed, added int64
	var removedLines, addedLines int
	oi, ni := 0, 0
	for _, e := range diff(oldLines, newLines) {
		switch e.kind {
		case editEqual:
			oi++
			ni++
		case editDelete:
			if oi < len(oldLens) {
				removed += int64(oldLens[oi])
			}
			oi++
			removedLines++
		case editInsert:
			if ni < len(newLens) {
				added += int64(newLens[ni])
			}
			ni++
			addedLines++
		}
	}

	return ChangeFootprint{
		Bytes:        max(removed, added),
		Lines:        max(removedLines, addedLines),
		RemovedBytes: removed,
		AddedBytes:   added,
		RemovedLines: removedLines,
		AddedLines:   addedLines,
		Exact:        true,
	}
}

// lineByteLengths returns the byte length of every line of s, including the
// "\n" terminator when the line has one. The slice length matches
// splitLines(s): a trailing newline does not create a phantom empty line.
//
// The byte length is measured on the ORIGINAL text (not on the trimmed line
// content), so a removed region keeps the exact size it had in the file.
func lineByteLengths(s string) []int {
	if s == "" {
		return nil
	}
	var out []int
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, i-start+1)
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, len(s)-start)
	}
	return out
}
