package core

import (
	"fmt"
	"strings"
)

// ChangeImpact analiza el impacto de un cambio en un archivo
type ChangeImpact struct {
	TotalLines        int      `json:"total_lines"`
	Occurrences       int      `json:"occurrences"`
	ChangePercentage  float64  `json:"change_percentage"`
	CharactersChanged int64    `json:"characters_changed"`
	IsRisky           bool     `json:"is_risky"`
	RiskLevel         string   `json:"risk_level"` // low, medium, high, critical
	RiskFactors       []string `json:"risk_factors"`
	PathFloor         string   `json:"path_floor,omitempty"`
	Reasons           []string `json:"reasons,omitempty"`
}

// RiskThresholds define los umbrales de riesgo configurables
type RiskThresholds struct {
	MediumPercentage  float64
	HighPercentage    float64
	MediumOccurrences int
	HighOccurrences   int
}

// DefaultRiskThresholds retorna los umbrales por defecto
func DefaultRiskThresholds() RiskThresholds {
	return RiskThresholds{
		MediumPercentage:  20.0,
		HighPercentage:    75.0,
		MediumOccurrences: 50,
		HighOccurrences:   100,
	}
}

// Percentage is only an attention signal when the file or the region this
// edit touches is large enough that a reader should stop. Any one of file
// lines, lines touched, or bytes is enough, so a long source file and a
// large one-line buffer can still escalate. A handful of lines at 100% cannot.
const (
	criticalMinLines   = 40
	criticalMinTouched = 30
	criticalMinBytes   = 2000

	highMinLines   = 20
	highMinTouched = 15
	highMinBytes   = 400

	mediumMinLines   = 10
	mediumMinTouched = 10
	mediumMinBytes   = 400
)

func textLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func lineCountWord(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func percentageScopeAllows(level string, totalLines, touched int, chars int64) bool {
	switch level {
	case "critical":
		return totalLines >= criticalMinLines || touched >= criticalMinTouched || chars >= criticalMinBytes
	case "high":
		return totalLines >= highMinLines || touched >= highMinTouched || chars >= highMinBytes
	case "medium":
		return totalLines >= mediumMinLines || touched >= mediumMinTouched || chars >= mediumMinBytes
	default:
		return false
	}
}

// applyPercentageRisk sets the percentage-derived risk level. It does not
// touch occurrence-count escalation, which is an absolute count already.
func applyPercentageRisk(impact *ChangeImpact, touched int, thresholds RiskThresholds) {
	if impact == nil {
		return
	}
	lines := impact.TotalLines
	chars := impact.CharactersChanged
	pct := impact.ChangePercentage
	switch {
	case pct >= 90.0 && percentageScopeAllows("critical", lines, touched, chars):
		impact.RiskLevel = "critical"
		impact.IsRisky = true
		impact.RiskFactors = append(impact.RiskFactors,
			fmt.Sprintf("⚠️ Almost complete file rewrite (%.1f%%, %s)", pct, lineCountWord(lines)))
	case pct >= thresholds.HighPercentage && percentageScopeAllows("high", lines, touched, chars):
		impact.RiskLevel = "high"
		impact.IsRisky = true
		impact.RiskFactors = append(impact.RiskFactors,
			fmt.Sprintf("⚠️ Large portion of file affected (%.1f%%, %s)", pct, lineCountWord(lines)))
	case pct >= thresholds.MediumPercentage && percentageScopeAllows("medium", lines, touched, chars):
		impact.RiskLevel = "medium"
		impact.IsRisky = true
		impact.RiskFactors = append(impact.RiskFactors,
			fmt.Sprintf("⚠️ Significant changes (%.1f%% of file, %s)", pct, lineCountWord(lines)))
	}
}

// CalculateChangeImpact analiza el impacto de una operación de edición
func CalculateChangeImpact(content, oldText, newText string, thresholds RiskThresholds) *ChangeImpact {
	// Normalize line endings so CRLF files match LF search text (Bug #23)
	content = normalizeLineEndings(content)
	oldText = normalizeLineEndings(oldText)
	newText = normalizeLineEndings(newText)

	return calculateChangeImpactFromStats(
		CountLines(content), len(content), strings.Count(content, oldText),
		oldText, newText, thresholds)
}

// calculateChangeImpactFromStats builds a ChangeImpact from pre-computed
// content statistics. Used by the streaming large-file edit path, which
// gathers the stats in a constant-memory pass and never holds the whole
// file. oldText/newText must already be LF-normalized; contentLen is the
// length of the normalized content.
func calculateChangeImpactFromStats(totalLines, contentLen, occurrences int, oldText, newText string, thresholds RiskThresholds) *ChangeImpact {
	impact := &ChangeImpact{
		TotalLines:  totalLines,
		Occurrences: occurrences,
		RiskFactors: []string{},
	}

	// Bytes affected by the edit. Honest metric: the DIFF between oldText and
	// newText — the bytes that actually differ — not the size of the region
	// the edit examined.
	//
	// The previous formula used (oldLen + newLen) * occurrences, which
	// double-counted every byte and produced inflated percentages. For
	// example, replacing 100 bytes with 100 bytes was reported as 200
	// bytes "changed" — exactly twice the real footprint. Combined with
	// the byte-by-byte alignment count in calculateMultiEditImpact (which
	// counts every shifted byte after an insertion as "changed"), small
	// targeted edits routinely tripped the CRITICAL threshold and emitted
	// alarmist warnings that did not reflect the actual edit scope.
	//
	// The scope bound (max(|oldText|,|newText|) * occurrences) fixed that
	// double-counting but kept over-weighting the REGION EXAMINED: replacing
	// 3 lines inside an 18-line old_text still reported 18 lines as changed,
	// so a targeted edit on a 39-line file was announced as a ~47% "large
	// edit" (issue #31). MeasureChange measures the diff instead: bytes that
	// do not move are not counted, and only the lines that really differ
	// count as the touched region.
	touched := 0
	if impact.Occurrences > 0 {
		footprint := MeasureChange(oldText, newText)
		impact.CharactersChanged = footprint.Bytes * int64(impact.Occurrences)
		touched = footprint.Lines * impact.Occurrences
	}

	// Calcular porcentaje del archivo afectado
	if contentLen > 0 {
		impact.ChangePercentage = (float64(impact.CharactersChanged) / float64(contentLen)) * 100.0
	}

	// Determinar nivel de riesgo. A percentage is a ratio: it is an attention
	// signal only when the file, or the region this edit touches, is large
	// enough that a reader should stop. A 4-line file at 100% is not that signal.
	impact.RiskLevel = "low"
	impact.IsRisky = false
	applyPercentageRisk(impact, touched, thresholds)

	// Validar número de ocurrencias
	if impact.Occurrences >= thresholds.HighOccurrences {
		if impact.RiskLevel == "low" || impact.RiskLevel == "medium" {
			impact.RiskLevel = "high"
		}
		impact.IsRisky = true
		impact.RiskFactors = append(impact.RiskFactors,
			fmt.Sprintf("⚠️ Very high occurrence count (%d replacements)", impact.Occurrences))
	} else if impact.Occurrences >= thresholds.MediumOccurrences {
		if impact.RiskLevel == "low" {
			impact.RiskLevel = "medium"
		}
		impact.IsRisky = true
		impact.RiskFactors = append(impact.RiskFactors,
			fmt.Sprintf("⚠️ High occurrence count (%d replacements)", impact.Occurrences))
	}

	// Factores adicionales de riesgo
	if impact.Occurrences == 0 {
		impact.RiskFactors = append(impact.RiskFactors, "⚠️ No matches found - operation will have no effect")
	}

	// Detectar cambios potencialmente peligrosos
	if len(oldText) > 0 && len(newText) == 0 {
		impact.RiskFactors = append(impact.RiskFactors, "⚠️ Deletion operation (replacing with empty string)")
	}

	if len(oldText) < 10 && impact.Occurrences > 100 {
		impact.RiskFactors = append(impact.RiskFactors, "⚠️ Short pattern with many matches - verify carefully")
	}

	return impact
}

// CalculateBatchImpact analiza el impacto de múltiples operaciones
func CalculateBatchImpact(operations []BatchImpactInfo, thresholds RiskThresholds) *BatchChangeImpact {
	batchImpact := &BatchChangeImpact{
		TotalFiles:           len(operations),
		TotalOccurrences:     0,
		AverageChangePercent: 0.0,
		RiskLevel:            "low",
		IsRisky:              false,
		RiskFactors:          []string{},
		HighRiskFiles:        []string{},
	}

	if len(operations) == 0 {
		return batchImpact
	}

	var totalChangePercent float64
	highRiskCount := 0

	for _, op := range operations {
		impact := CalculateChangeImpact(op.Content, op.OldText, op.NewText, thresholds)
		ApplyPathFloor(impact, op.FilePath, thresholds)

		batchImpact.TotalOccurrences += impact.Occurrences
		totalChangePercent += impact.ChangePercentage

		if impact.RiskLevel == "high" || impact.RiskLevel == "critical" {
			highRiskCount++
			batchImpact.HighRiskFiles = append(batchImpact.HighRiskFiles, op.FilePath)
		}
	}

	batchImpact.AverageChangePercent = totalChangePercent / float64(len(operations))

	// Determinar riesgo del batch
	if highRiskCount > len(operations)/2 {
		// Más del 50% son archivos de alto riesgo
		batchImpact.RiskLevel = "critical"
		batchImpact.IsRisky = true
		batchImpact.RiskFactors = append(batchImpact.RiskFactors,
			fmt.Sprintf("⚠️ %d of %d files are high risk", highRiskCount, len(operations)))
	} else if highRiskCount > 0 {
		batchImpact.RiskLevel = "high"
		batchImpact.IsRisky = true
		batchImpact.RiskFactors = append(batchImpact.RiskFactors,
			fmt.Sprintf("⚠️ %d high-risk files detected", highRiskCount))
	} else if len(operations) > 50 {
		// Muchos archivos afectados
		batchImpact.RiskLevel = "medium"
		batchImpact.IsRisky = true
		batchImpact.RiskFactors = append(batchImpact.RiskFactors,
			fmt.Sprintf("⚠️ Large batch operation (%d files)", len(operations)))
	} else if batchImpact.TotalOccurrences > 200 {
		// Muchas ocurrencias totales
		batchImpact.RiskLevel = "medium"
		batchImpact.IsRisky = true
		batchImpact.RiskFactors = append(batchImpact.RiskFactors,
			fmt.Sprintf("⚠️ High total occurrence count (%d)", batchImpact.TotalOccurrences))
	}

	return batchImpact
}

// BatchImpactInfo contiene información para analizar impacto de batch
type BatchImpactInfo struct {
	FilePath string
	Content  string
	OldText  string
	NewText  string
}

// BatchChangeImpact representa el impacto de operaciones batch
type BatchChangeImpact struct {
	TotalFiles           int      `json:"total_files"`
	TotalOccurrences     int      `json:"total_occurrences"`
	AverageChangePercent float64  `json:"average_change_percent"`
	IsRisky              bool     `json:"is_risky"`
	RiskLevel            string   `json:"risk_level"`
	RiskFactors          []string `json:"risk_factors"`
	HighRiskFiles        []string `json:"high_risk_files"`
}

// FormatRiskWarning genera un mensaje de advertencia formateado
func (ci *ChangeImpact) FormatRiskWarning() string {
	if !ci.IsRisky {
		return ""
	}

	var warning strings.Builder

	warning.WriteString(fmt.Sprintf("⚠️  RISK LEVEL: %s\n", strings.ToUpper(ci.RiskLevel)))
	warning.WriteString(fmt.Sprintf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n"))
	warning.WriteString(fmt.Sprintf("Impact Analysis:\n"))
	warning.WriteString(fmt.Sprintf("  • %.1f%% of file will change\n", ci.ChangePercentage))
	warning.WriteString(fmt.Sprintf("  • %d occurrence(s) to replace\n", ci.Occurrences))
	warning.WriteString(fmt.Sprintf("  • ~%d characters affected\n\n", ci.CharactersChanged))

	if len(ci.RiskFactors) > 0 {
		warning.WriteString("Risk Factors:\n")
		for _, factor := range ci.RiskFactors {
			warning.WriteString(fmt.Sprintf("  %s\n", factor))
		}
		warning.WriteString("\n")
	}

	warning.WriteString("Recommended Actions:\n")
	warning.WriteString("  1. Use 'analyze_edit' first to see full preview\n")
	warning.WriteString("  2. Verify the change is intentional\n")
	warning.WriteString("  3. Add 'force: true' to confirm if certain\n")
	warning.WriteString("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")

	return warning.String()
}

// FormatBatchRiskWarning genera un mensaje de advertencia para batch operations
func (bci *BatchChangeImpact) FormatBatchRiskWarning() string {
	if !bci.IsRisky {
		return ""
	}

	var warning strings.Builder

	warning.WriteString(fmt.Sprintf("⚠️  BATCH RISK LEVEL: %s\n", strings.ToUpper(bci.RiskLevel)))
	warning.WriteString(fmt.Sprintf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n"))
	warning.WriteString(fmt.Sprintf("Batch Impact Analysis:\n"))
	warning.WriteString(fmt.Sprintf("  • %d files affected\n", bci.TotalFiles))
	warning.WriteString(fmt.Sprintf("  • %d total replacements\n", bci.TotalOccurrences))
	warning.WriteString(fmt.Sprintf("  • %.1f%% average change per file\n\n", bci.AverageChangePercent))

	if len(bci.RiskFactors) > 0 {
		warning.WriteString("Risk Factors:\n")
		for _, factor := range bci.RiskFactors {
			warning.WriteString(fmt.Sprintf("  %s\n", factor))
		}
		warning.WriteString("\n")
	}

	if len(bci.HighRiskFiles) > 0 {
		warning.WriteString("High-Risk Files:\n")
		for i, file := range bci.HighRiskFiles {
			if i >= 5 {
				warning.WriteString(fmt.Sprintf("  ... and %d more\n", len(bci.HighRiskFiles)-5))
				break
			}
			warning.WriteString(fmt.Sprintf("  • %s\n", file))
		}
		warning.WriteString("\n")
	}

	warning.WriteString("Recommended Actions:\n")
	warning.WriteString("  1. Use 'validate_only: true' to preview all changes\n")
	warning.WriteString("  2. Review high-risk files carefully\n")
	warning.WriteString("  3. Add 'force: true' to proceed if certain\n")
	warning.WriteString("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")

	return warning.String()
}

// ShouldBlockOperation determines if an operation should be blocked.
// Returns false for all risk levels — blocking is disabled (Bug #22: always warn, never block).
// MEDIUM, HIGH, and CRITICAL risk auto-proceed with backup + warning.
// Use force: true only to bypass interactive confirmation prompts, not to override blocking.
func (ci *ChangeImpact) ShouldBlockOperation(force bool) bool {
	return false
}

// IsSmallFile returns true when the file is too small for percentage-based risk metrics.
// For small files, percentage changes are meaningless (e.g., 1 line → 36 lines = 3500% but trivial).
func (ci *ChangeImpact) IsSmallFile() bool {
	return ci.TotalLines < 10 && ci.CharactersChanged < 200
}

// Visibility threshold for FormatRiskNotice. Edits whose measured change is
// below this percentage of the file are silenced entirely — the backup still
// exists, but routine targeted edits no longer emit any notice.
const noticeMinPercent = 10.0

// Verify-hint threshold. At or above this percentage of the file, the
// notice appends a non-imperative "verify with read_file(mode:\"tail\")
// if needed" suggestion. Below this, the suggestion is omitted to avoid
// seeding doubt about edits whose footprint is moderate.
const noticeVerifyHintPercent = 40.0

// FormatRiskNotice generates a non-blocking, INFORMATIONAL note appended to
// success responses. Tone: factual, lowercase, no panic vocabulary.
//
// Design notes (the user explicitly chose this shape):
//   - Word "RISK" and emoji ⚠️ are deliberately gone. They produced reflexive
//     undo behaviour against edits that were perfectly fine — the previous
//     formula counted every shifted byte as "changed" and tripped CRITICAL
//     for routine 3-replacement edits.
//   - The verify hint is preserved (option C in the discussion) but reframed
//     as a conditional suggestion ("if needed") and only at >=40%, so it
//     stops appearing on every medium-sized edit.
//   - Below 10% the notice is silenced entirely. The backup record is still
//     written; absence of a notice is not absence of a backup.
func (ci *ChangeImpact) FormatRiskNotice(backupID string, filePath ...string) string {
	if !ci.IsRisky || ci.RiskLevel == "low" {
		return ""
	}

	var notice strings.Builder

	if ci.IsSmallFile() {
		// Small file: percentage is meaningless. Report counts honestly.
		notice.WriteString(fmt.Sprintf("\nnote: edit on small file (%d lines, ~%d bytes affected, %d replacements)",
			ci.TotalLines, ci.CharactersChanged, ci.Occurrences))
		if backupID != "" {
			notice.WriteString(fmt.Sprintf(". backup:%s", backupID))
		}
		notice.WriteString("\n")
		return notice.String()
	}

	// Below the visibility threshold the notice is suppressed entirely.
	if ci.ChangePercentage < noticeMinPercent {
		return ""
	}

	// Pick a neutral magnitude word from the percentage. We deliberately do
	// NOT echo the internal RiskLevel ("critical", "high") because those
	// strings carry pre-existing alarm semantics for both human and AI
	// readers. The percentage and byte count speak for themselves.
	magnitude := "edit"
	switch {
	case ci.ChangePercentage >= 80.0:
		magnitude = "very large edit"
	case ci.ChangePercentage >= noticeVerifyHintPercent:
		magnitude = "large edit"
	}

	// Bug #21: cap the displayed percentage at 100%. The honest-scope formula
	// (Σ max(|oldText|,|newText|) / fileSize × 100) is an upper bound on bytes
	// touched and can exceed 100% when edits are net-insertions. The magnitude
	// word ("large edit" / "very large edit") already encodes severity above
	// the 40%/80% thresholds, so printing "137% of file" is misleading — it
	// reads as "the file grew beyond its size" when it didn't. The
	// change_percentage JSON field is left untouched; only the *displayed*
	// value in the notice string is clamped.
	displayPct := ci.ChangePercentage
	if displayPct > 100 {
		displayPct = 100
	}
	notice.WriteString(fmt.Sprintf("\nnote: %s (~%d bytes affected, %s, %d replacements, %.0f%% of file)",
		magnitude, ci.CharactersChanged, lineCountWord(ci.TotalLines), ci.Occurrences, displayPct))

	if backupID != "" {
		notice.WriteString(fmt.Sprintf(". backup:%s", backupID))
	}

	// Verify hint only at or above the configured threshold. Conditional
	// phrasing ("if needed"), not imperative.
	if ci.ChangePercentage >= noticeVerifyHintPercent {
		if len(filePath) > 0 && filePath[0] != "" {
			notice.WriteString(fmt.Sprintf(" — verify with read_file(\"%s\", mode:\"tail\") if needed", filePath[0]))
		} else {
			notice.WriteString(" — verify with read_file(mode:\"tail\") if needed")
		}
	}
	notice.WriteString("\n")

	return notice.String()
}

// GetRecommendation returns a recommendation based on risk level
func (ci *ChangeImpact) GetRecommendation() string {
	switch ci.RiskLevel {
	case "critical":
		return "CRITICAL risk - auto-backup created. Use backup(action:\"undo_last\") to revert if needed. VERIFY: read_file(mode:\"tail\") to confirm file is complete."
	case "high":
		return "HIGH risk - auto-backup created. Use backup(action:\"undo_last\") to revert if needed. VERIFY: read_file(mode:\"tail\") to confirm file is complete."
	case "medium":
		return "MEDIUM risk - auto-backup created. Use backup(action:\"undo_last\") to revert if needed."
	default:
		return "Low risk operation."
	}
}
