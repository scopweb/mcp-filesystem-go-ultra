package mcpserver

import (
	"fmt"
	"log"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mcp/filesystem-ultra/core"
)

// formatChangeAnalysis formats a ChangeAnalysis struct as human-readable text
func formatChangeAnalysis(analysis *core.ChangeAnalysis) string {
	var result strings.Builder

	// Header
	result.WriteString("Change Analysis (Plan Mode - Dry Run)\n")
	result.WriteString("---\n\n")

	// Basic info
	result.WriteString(fmt.Sprintf("File: %s\n", analysis.FilePath))
	result.WriteString(fmt.Sprintf("Operation: %s\n", analysis.OperationType))
	result.WriteString(fmt.Sprintf("File exists: %v\n", analysis.FileExists))

	// Risk assessment
	result.WriteString(fmt.Sprintf("\nRisk Level: %s\n", strings.ToUpper(analysis.RiskLevel)))

	// Risk factors
	if len(analysis.RiskFactors) > 0 {
		result.WriteString("\nRisk Factors:\n")
		for _, factor := range analysis.RiskFactors {
			result.WriteString(fmt.Sprintf("  - %s\n", factor))
		}
	}

	// Changes summary
	result.WriteString("\nChanges Summary:\n")
	if analysis.LinesAdded > 0 {
		result.WriteString(fmt.Sprintf("  + %d lines added\n", analysis.LinesAdded))
	}
	if analysis.LinesRemoved > 0 {
		result.WriteString(fmt.Sprintf("  - %d lines removed\n", analysis.LinesRemoved))
	}
	if analysis.LinesModified > 0 {
		result.WriteString(fmt.Sprintf("  ~ %d lines modified\n", analysis.LinesModified))
	}

	// Impact
	result.WriteString(fmt.Sprintf("\nImpact: %s\n", analysis.Impact))

	// Preview
	if analysis.Preview != "" {
		result.WriteString(fmt.Sprintf("\nPreview:\n%s\n", analysis.Preview))
	}

	// Suggestions
	if len(analysis.Suggestions) > 0 {
		result.WriteString("\nSuggestions:\n")
		for _, suggestion := range analysis.Suggestions {
			result.WriteString(fmt.Sprintf("  - %s\n", suggestion))
		}
	}

	// Efficiency tip (token savings)
	if analysis.EfficiencyTip != "" {
		result.WriteString("\n" + analysis.EfficiencyTip + "\n")
	}

	// Additional info
	result.WriteString("\nAdditional Info:\n")
	result.WriteString(fmt.Sprintf("  - Backup would be created: %v\n", analysis.WouldCreateBackup))
	result.WriteString(fmt.Sprintf("  - Estimated time: %s\n", analysis.EstimatedTime))

	result.WriteString("\n---\n")
	result.WriteString("This is a DRY RUN - no changes were made\n")

	return result.String()
}

// toIfaceSlice converts []string to []interface{} (for building arguments)
func toIfaceSlice(in []string) []interface{} {
	out := make([]interface{}, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}

// parseSize parses size strings like "50MB", "1GB", etc.
func parseSize(sizeStr string) (int64, error) {
	sizeStr = strings.ToUpper(strings.TrimSpace(sizeStr))

	var multiplier int64 = 1
	if strings.HasSuffix(sizeStr, "KB") {
		multiplier = 1024
		sizeStr = strings.TrimSuffix(sizeStr, "KB")
	} else if strings.HasSuffix(sizeStr, "MB") {
		multiplier = 1024 * 1024
		sizeStr = strings.TrimSuffix(sizeStr, "MB")
	} else if strings.HasSuffix(sizeStr, "GB") {
		multiplier = 1024 * 1024 * 1024
		sizeStr = strings.TrimSuffix(sizeStr, "GB")
	}

	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size format: %s", sizeStr)
	}

	return size * multiplier, nil
}

// formatBatchResult formats a BatchResult as human-readable text
func formatBatchResult(result core.BatchResult) string {
	var sb strings.Builder

	if result.ValidationOnly {
		sb.WriteString("Batch Validation Results\n")
		sb.WriteString("---\n\n")
		if result.Success {
			sb.WriteString(fmt.Sprintf("All %d operations validated successfully\n", result.TotalOps))
			sb.WriteString("Ready to execute\n")
		} else {
			sb.WriteString("Validation failed\n")
			sb.WriteString(fmt.Sprintf("Errors: %v\n", result.Errors))
		}
		return sb.String()
	}

	// Execution results
	if result.Success {
		sb.WriteString("Batch Operations Completed Successfully\n")
	} else {
		sb.WriteString("Batch Operations Failed\n")
	}
	sb.WriteString("---\n\n")

	sb.WriteString("Summary:\n")
	sb.WriteString(fmt.Sprintf("  Total operations: %d\n", result.TotalOps))
	sb.WriteString(fmt.Sprintf("  Completed: %d\n", result.CompletedOps))
	sb.WriteString(fmt.Sprintf("  Failed: %d\n", result.FailedOps))
	sb.WriteString(fmt.Sprintf("  Execution time: %s\n", result.ExecutionTime))

	if result.BackupPath != "" {
		sb.WriteString(fmt.Sprintf("  Backup created: %s\n", result.BackupPath))
	}

	if result.RollbackStatus != "" {
		sb.WriteString(fmt.Sprintf("Rollback: %s\n%v\n", result.RollbackStatus, result.RollbackErrors))
	}
	if result.RollbackDone {
		sb.WriteString("\nRollback performed - all changes reverted\n")
	}

	// Individual operation results
	sb.WriteString("\nOperation Details:\n")
	for _, opResult := range result.Results {
		status := "OK"
		if !opResult.Success {
			status = "FAIL"
		} else if opResult.Skipped {
			status = "SKIP"
		}

		sb.WriteString(fmt.Sprintf("  [%s] [%d] %s: %s", status, opResult.Index, opResult.Type, opResult.Path))

		if opResult.BytesAffected > 0 {
			sb.WriteString(fmt.Sprintf(" (%s)", formatSize(opResult.BytesAffected)))
		}

		if opResult.Error != "" {
			sb.WriteString(fmt.Sprintf(" - Error: %s", opResult.Error))
		}

		sb.WriteString("\n")
	}

	if len(result.Errors) > 0 {
		sb.WriteString("\nErrors:\n")
		for _, err := range result.Errors {
			sb.WriteString(fmt.Sprintf("  - %s\n", err))
		}
	}

	return sb.String()
}

// formatPipelineResult formats pipeline execution results for display
func formatPipelineResult(result *core.PipelineResult, compact bool) string {
	if result == nil {
		return "ERROR: No result returned"
	}

	if compact && !result.Verbose {
		// Compact mode: one-line summary
		status := "OK"
		if !result.Success {
			status = "FAIL"
		}
		riskInfo := ""
		if result.OverallRiskLevel != "" && result.OverallRiskLevel != "LOW" {
			riskInfo = fmt.Sprintf(" | %s risk", strings.ToLower(result.OverallRiskLevel))
		}
		// Include error details from failed steps (Bug #21: silent failures)
		errorInfo := ""
		if !result.Success {
			for _, sr := range result.Results {
				if sr.Error != "" {
					errorInfo = fmt.Sprintf(" | %s:%s: %s", sr.StepID, sr.Action, sr.Error)
					break // Show first error only in compact mode
				}
			}
			if errorInfo == "" && result.RollbackPerformed {
				errorInfo = " | rolled back"
			}
		}
		if result.RollbackStatus != "" {
			errorInfo += fmt.Sprintf(" | rollback:%s %v", result.RollbackStatus, result.RollbackErrors)
		}
		return fmt.Sprintf("%s: %d/%d steps | %d files | %d edits%s%s",
			status, result.CompletedSteps, result.TotalSteps,
			len(result.FilesAffected), result.TotalEdits, riskInfo, errorInfo)
	}

	// Verbose mode: detailed output
	var output strings.Builder

	if result.DryRun {
		output.WriteString("DRY RUN - No changes made\n")
	}

	output.WriteString("---\n")
	output.WriteString(fmt.Sprintf("Pipeline: %s\n", result.Name))

	if result.Success {
		output.WriteString("Success: true\n")
	} else {
		output.WriteString("Success: false\n")
	}

	output.WriteString(fmt.Sprintf("Steps: %d/%d completed\n", result.CompletedSteps, result.TotalSteps))
	output.WriteString(fmt.Sprintf("Duration: %v\n", result.TotalDuration))

	if result.BackupID != "" {
		output.WriteString(fmt.Sprintf("Backup: %s\n", result.BackupID))
	}

	if result.RollbackStatus != "" {
		output.WriteString(fmt.Sprintf("Rollback: %s\n%v\n", result.RollbackStatus, result.RollbackErrors))
	} else if result.RollbackPerformed {
		output.WriteString("Rollback: performed\n")
	}

	output.WriteString("\nStep Results:\n\n")

	for i, stepResult := range result.Results {
		stepNum := i + 1
		status := "OK"
		if !stepResult.Success {
			status = "FAIL"
		}

		output.WriteString(fmt.Sprintf("%d. %s [%s] %s\n",
			stepNum, stepResult.StepID, stepResult.Action, status))
		output.WriteString(fmt.Sprintf("   Duration: %v\n", stepResult.Duration))

		if len(stepResult.FilesMatched) > 0 {
			output.WriteString(fmt.Sprintf("   Files: %d matched\n", len(stepResult.FilesMatched)))
			if len(stepResult.FilesMatched) <= 5 {
				for _, f := range stepResult.FilesMatched {
					output.WriteString(fmt.Sprintf("     - %s\n", f))
				}
			} else {
				for j := 0; j < 3; j++ {
					output.WriteString(fmt.Sprintf("     - %s\n", stepResult.FilesMatched[j]))
				}
				output.WriteString(fmt.Sprintf("     ... and %d more\n", len(stepResult.FilesMatched)-3))
			}
		}

		if stepResult.EditsApplied > 0 {
			output.WriteString(fmt.Sprintf("   Edits: %d replacements\n", stepResult.EditsApplied))
		}

		if len(stepResult.Counts) > 0 {
			totalCount := 0
			for _, count := range stepResult.Counts {
				totalCount += count
			}
			output.WriteString(fmt.Sprintf("   Counts: %d total occurrences\n", totalCount))

			// Verbose: per-file counts
			if result.Verbose {
				for file, count := range stepResult.Counts {
					output.WriteString(fmt.Sprintf("     %s: %d\n", file, count))
				}
			}
		}

		// Verbose: include file contents from read_ranges
		if result.Verbose && len(stepResult.Content) > 0 {
			for file, content := range stepResult.Content {
				output.WriteString(fmt.Sprintf("   --- %s ---\n", file))
				// Truncate content to avoid massive output
				lines := strings.Split(content, "\n")
				if len(lines) > 50 {
					for _, line := range lines[:25] {
						output.WriteString(fmt.Sprintf("   %s\n", line))
					}
					output.WriteString(fmt.Sprintf("   ... (%d lines omitted) ...\n", len(lines)-50))
					for _, line := range lines[len(lines)-25:] {
						output.WriteString(fmt.Sprintf("   %s\n", line))
					}
				} else {
					for _, line := range lines {
						output.WriteString(fmt.Sprintf("   %s\n", line))
					}
				}
			}
		}

		// Verbose: full file list when more than 5
		if result.Verbose && len(stepResult.FilesMatched) > 5 {
			output.WriteString("   All files:\n")
			for _, f := range stepResult.FilesMatched {
				output.WriteString(fmt.Sprintf("     - %s\n", f))
			}
		}

		if stepResult.RiskLevel != "" && stepResult.RiskLevel != "LOW" {
			output.WriteString(fmt.Sprintf("   Risk: %s\n", stepResult.RiskLevel))
		}

		if stepResult.Error != "" {
			output.WriteString(fmt.Sprintf("   Error: %s\n", stepResult.Error))
		}

		output.WriteString("\n")
	}

	output.WriteString("---\n")
	output.WriteString(fmt.Sprintf("Files affected: %d\n", len(result.FilesAffected)))
	output.WriteString(fmt.Sprintf("Total edits: %d\n", result.TotalEdits))

	if result.OverallRiskLevel != "" {
		output.WriteString(fmt.Sprintf("Overall risk: %s\n", result.OverallRiskLevel))
	}

	return output.String()
}

// truncateContent truncates content based on mode and max lines
// autoTruncateLargeFileLines is the line threshold above which read_file (full-file
// mode, no range) automatically truncates and appends a total-lines footer.
// This prevents silent MCP-response truncation from hiding the real extent of
// large files — the model always sees how many lines exist and how to read more.
//
// Fix #6 (v4.5.26): lowered from 500 → 300 lines after the proxy log showed
// dozens of full-file reads of 700-1500-line .razor files, each costing
// 7-15K output tokens. 300 covers ~95% of in-edit Razor files; the footer
// tells the model how to read the rest with start_line/end_line.
const autoTruncateLargeFileLines = 300

// defaultHeadTailMaxLines is the server cap when mode is head or tail and
// max_lines is omitted. An explicit max_lines is a selection, not this cap.
const defaultHeadTailMaxLines = 100

const (
	cutAutoCap        = "auto_cap"
	cutServerMaxLines = "server_max_lines"
	cutLineWidth      = "line_width"
	cutCharSpill      = "char_spill"
)

// claudeSpillChars is the Claude Code text-result size above which the
// client saves the body to a file and the agent reads it with the native
// Read tool. Stay at or under this with the existing continuation. It is
// not a 40000-character product cap.
const claudeSpillChars = 50000

type readProjection struct {
	Text          string
	Truncated     bool
	StartLine     int
	EndLine       int
	TotalLines    int
	ContinueAt    int
	Cut           string
	LineOffset    int    // bytes already skipped at the start of StartLine
	ResumeOffset  int    // byte offset into ContinueAt; 0 means the next line starts at byte 0
	ContinueParam string // footer cursor name; empty means start_line. diff_files uses offset.
	Limit         int    // byte budget of this projection; 0 means claudeSpillChars
	Err           string // invalid byte_offset; handlers must not treat this as a read
}

func splitContentLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func truncatedPrefixFooter(shown, total, chunk int) string {
	return fmt.Sprintf(
		"\n[Truncated: showing lines 1-%d of %d. To continue: start_line=%d, max_lines=%d]",
		shown, total, shown+1, chunk)
}

func selectionFooter(path string, startLine, endLine, total int) string {
	return fmt.Sprintf("\n\n[Lines %d-%d of %d total lines in %s]",
		startLine, endLine, total, filepath.Base(path))
}

func rangeFooter(path string, startLine, endLine, total int) string {
	return selectionFooter(path, startLine, endLine, total)
}

func projectPrefix(p readProjection, path string, lines []string, maxLines int, explicit bool) readProjection {
	total := len(lines)
	if total <= maxLines {
		return p
	}
	p.StartLine = 1
	p.EndLine = maxLines
	body := strings.Join(lines[:maxLines], "\n")
	if explicit {
		p.Text = body + selectionFooter(path, 1, maxLines, total)
		return p
	}
	p.Truncated = true
	p.ContinueAt = maxLines + 1
	p.Cut = cutServerMaxLines
	p.Text = body + truncatedPrefixFooter(maxLines, total, maxLines)
	return p
}

func projectTail(p readProjection, path string, lines []string, maxLines int, explicit bool) readProjection {
	total := len(lines)
	if total <= maxLines {
		return p
	}
	p.StartLine = total - maxLines + 1
	p.EndLine = total
	body := strings.Join(lines[total-maxLines:], "\n")
	if explicit {
		p.Text = body + selectionFooter(path, p.StartLine, total, total)
		return p
	}
	p.Truncated = true
	p.Cut = cutServerMaxLines
	p.Text = body + fmt.Sprintf(
		"\n[Truncated: showing last %d of %d lines. Increase max_lines or use start_line to read earlier lines]", maxLines, total)
	return p
}

func readRangeArgs(args map[string]interface{}) (startLine, endLine, maxLines int, mode string, lineLimit int, lineLimitSet bool) {
	mode = "all"
	if args == nil {
		return
	}
	if ml, ok := args["max_lines"].(float64); ok {
		maxLines = int(ml)
	}
	if m, ok := args["mode"].(string); ok && m != "" {
		mode = m
	}
	if sl, ok := args["start_line"].(float64); ok {
		startLine = int(sl)
	}
	if el, ok := args["end_line"].(float64); ok {
		endLine = int(el)
	}
	if mll, ok := args["max_line_length"].(float64); ok {
		lineLimit = int(mll)
		lineLimitSet = true
	}
	return
}

// lineNumbersArg reports whether the text block should carry absolute line
// numbers. Omitted means yes. structuredContent.content is never numbered.
func lineNumbersArg(args map[string]interface{}) bool {
	if args == nil {
		return true
	}
	if v, ok := args["line_numbers"].(bool); ok {
		return v
	}
	return true
}

// formatNumberedLines prefixes each file line with its absolute number
// and one space ("12 line"). The old cat -n form (6-wide + tab) cost about
// 17 % more tokens on the measured sample and is no longer emitted. A trailing
// CR on a line is kept so a CRLF body still round-trips if the prefix is
// stripped. This is a text-block presentation only.
func formatNumberedLines(body string, startLine int) string {
	if body == "" {
		return ""
	}
	if startLine < 1 {
		startLine = 1
	}
	nl := string([]byte{10})
	trailingNL := strings.HasSuffix(body, nl)
	lines := strings.Split(body, nl)
	if trailingNL && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var b strings.Builder
	b.Grow(len(body) + len(lines)*4)
	for i, line := range lines {
		b.WriteString(strconv.Itoa(startLine + i))
		b.WriteByte(' ')
		b.WriteString(line)
		b.WriteString(nl)
	}
	return b.String()
}

// splitReadFooters separates file lines from the presentation footers
// projectRead appends. The width footer is peeled first because applyLineLimit
// adds it after the range footer.
func splitReadFooters(text string) (body, footer string) {
	body = text
	nl := string([]byte{10})
	marker := nl + "[truncated "
	if i := strings.LastIndex(body, marker); i >= 0 && len(body)-i <= 80 {
		rest := body[i:]
		if strings.Count(rest, nl) == 1 && strings.Contains(rest, "max_line_length=") && strings.HasSuffix(rest, "]") {
			footer = rest
			body = body[:i]
		}
	}
	stripped := stripProjectionFooter(body)
	if len(stripped) < len(body) {
		footer = body[len(stripped):] + footer
		body = stripped
	}
	return body, footer
}

// numberedReadFallback is the readable text block for a read. File lines are
// numbered; footers are not. If prefixes would push a spill-sized page over
// claudeSpillChars, the raw text is returned so the client cap still holds.
// structuredContent.content stays the unnumbered body.
func numberedReadFallback(text string, startLine int) string {
	body, footer := splitReadFooters(text)
	if body == "" {
		return text
	}
	out := formatNumberedLines(body, startLine) + footer
	if len(out) > claudeSpillChars {
		return text
	}
	return out
}

func projectRead(content, path string, startLine, endLine, maxLines int, mode string, lineLimit int) readProjection {
	return projectReadCursor(content, path, startLine, endLine, maxLines, mode, lineLimit, 0, 0)
}

// projectReadCursor is projectRead with a byte offset into start_line and an
// optional text budget. maxBytes <= 0 uses claudeSpillChars. lineOffset must
// be a rune boundary inside that line; an invalid offset sets Err.
func projectReadCursor(content, path string, startLine, endLine, maxLines int, mode string, lineLimit, lineOffset, maxBytes int) readProjection {
	lines := splitContentLines(content)
	if lineOffset > 0 && startLine <= 0 {
		startLine = 1
	}
	if msg := trimLineByteOffset(lines, startLine, lineOffset); msg != "" {
		return readProjection{Err: msg, TotalLines: len(lines), StartLine: startLine}
	}
	total := len(lines)
	p := readProjection{Text: content, StartLine: 1, EndLine: total, TotalLines: total, LineOffset: lineOffset}
	explicitCap := maxLines > 0

	if startLine > 0 || endLine > 0 {
		if startLine <= 0 {
			startLine = 1
		}
		if endLine <= 0 {
			endLine = total
		}
		if total == 0 {
			p.StartLine, p.EndLine = startLine, 0
			p.Text = rangeFooter(path, startLine, 0, 0)
			return clampFormattedSpillLimit(applyLineLimit(p, lineLimit), path, maxBytes)
		}
		if startLine > total {
			p.StartLine, p.EndLine = startLine, total
			p.Text = rangeFooter(path, startLine, total, total)
			return clampFormattedSpillLimit(applyLineLimit(p, lineLimit), path, maxBytes)
		}
		if endLine > total {
			endLine = total
		}
		if endLine < startLine {
			endLine = startLine
		}
		body := strings.Join(lines[startLine-1:endLine], "\n")
		p.StartLine, p.EndLine = startLine, endLine
		p.Text = body + rangeFooter(path, startLine, endLine, total)
		return clampFormattedSpillLimit(applyLineLimit(p, lineLimit), path, maxBytes)
	}

	if mode == "head" || mode == "tail" || maxLines > 0 {
		if maxLines <= 0 {
			maxLines = defaultHeadTailMaxLines
		}
		switch mode {
		case "tail":
			p = projectTail(p, path, lines, maxLines, explicitCap)
		default:
			p = projectPrefix(p, path, lines, maxLines, explicitCap)
		}
		return clampFormattedSpillLimit(applyLineLimit(p, lineLimit), path, maxBytes)
	}

	if total > autoTruncateLargeFileLines {
		p.EndLine = autoTruncateLargeFileLines
		p.Truncated = true
		p.ContinueAt = autoTruncateLargeFileLines + 1
		p.Cut = cutAutoCap
		p.Text = autoTruncateLargeFile(content, path)
	}
	return clampFormattedSpillLimit(applyLineLimit(p, lineLimit), path, maxBytes)
}

func clampFormattedSpill(p readProjection, path string) readProjection {
	return clampFormattedSpillLimit(p, path, claudeSpillChars)
}

func applyLineLimit(p readProjection, lineLimit int) readProjection {
	if lineLimit <= 0 {
		return p
	}
	before := p.Text
	p.Text = truncateLineWidths(p.Text, lineLimit)
	if p.Text != before {
		p.Truncated = true
		if p.Cut == "" {
			p.Cut = cutLineWidth
		} else if !strings.Contains(p.Cut, cutLineWidth) {
			p.Cut += "+" + cutLineWidth
		}
	}
	return p
}

// autoTruncateLargeFile truncates large files read without a range and appends a
// footer identical in style to ReadFileRange so the model always knows:
//   - how many lines it received
//   - the real total
//   - which params to use to read the rest
//
// Files with <= autoTruncateLargeFileLines lines are returned unchanged.
func autoTruncateLargeFile(content, path string) string {
	lines := strings.Split(content, "\n")
	// strings.Split on a newline-terminated string yields a trailing empty
	// element (e.g. "a\nb\n" → ["a","b",""]). Remove it so the line count
	// matches what editors and ReadFileRange report.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)
	if total <= autoTruncateLargeFileLines {
		return content
	}
	shown := lines[:autoTruncateLargeFileLines]
	base := filepath.Base(path)
	next := autoTruncateLargeFileLines + 1
	nextEnd := autoTruncateLargeFileLines * 2
	if nextEnd > total {
		nextEnd = total
	}
	return strings.Join(shown, "\n") + fmt.Sprintf(
		"\n\n[Lines 1-%d of %d total lines in %s — use start_line/end_line to read more, e.g. start_line=%d end_line=%d]",
		autoTruncateLargeFileLines, total, base, next, nextEnd,
	)
}

func truncateContent(content string, maxLines int, mode string) string {
	lines := strings.Split(content, "\n")
	totalLines := len(lines)

	if maxLines <= 0 {
		maxLines = 100 // Default
	}

	var result []string
	var truncMsg string

	switch mode {
	case "head":
		if totalLines <= maxLines {
			return content
		}
		result = lines[:maxLines]
		truncMsg = truncatedPrefixFooter(maxLines, totalLines, maxLines)

	case "tail":
		if totalLines <= maxLines {
			return content
		}
		result = lines[totalLines-maxLines:]
		truncMsg = fmt.Sprintf("\n[Truncated: showing last %d of %d lines. Increase max_lines or use start_line to read more]", maxLines, totalLines)

	default: // "all" or unspecified
		if maxLines > 0 && totalLines > maxLines {
			result = lines[:maxLines]
			truncMsg = truncatedPrefixFooter(maxLines, totalLines, maxLines)
		} else {
			return content
		}
	}

	return strings.Join(result, "\n") + truncMsg
}

// defaultHeadTailLineLength is the cut -c equivalent applied to head/tail reads
// when max_line_length is omitted. Stops a single fat log line from blowing
// the token budget. Full-file and range reads are never auto-cut (edit_file
// needs exact text). Pass max_line_length:0 to disable on head/tail.
const defaultHeadTailLineLength = 300

// truncateLineWidths chops each line to maxLen runes (like `cut -c1-N`) and
// appends a one-line footer when anything was cut. maxLen <= 0 is a no-op.
func truncateLineWidths(content string, maxLen int) string {
	if maxLen <= 0 || content == "" {
		return content
	}
	lines := strings.Split(content, "\n")
	cut := 0
	for i, line := range lines {
		runes := []rune(line)
		if len(runes) > maxLen {
			lines[i] = string(runes[:maxLen]) + "…"
			cut++
		}
	}
	out := strings.Join(lines, "\n")
	if cut > 0 {
		out += fmt.Sprintf("\n[truncated %d line(s) to max_line_length=%d]", cut, maxLen)
	}
	return out
}

// parseReplacementCount extracts the total replacement count from a SearchAndReplace
// engine response (format: "... Total replacements: N ...").
func parseReplacementCount(text string) int {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "Total replacements:") || strings.Contains(line, "Would-be replacements:") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				var n int
				fmt.Sscanf(strings.TrimSpace(parts[1]), "%d", &n)
				return n
			}
		}
	}
	return 0
}

// formatSize formats bytes to human readable format
func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// setupLogging configures logging based on configuration
// parseLogLevel maps --log-level to a slog level. Empty means info.
func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("--log-level must be one of debug, info, warn, error (got %q)", s)
	}
}

// setupLogging applies --log-level and --debug to the process logger.
// Diagnostics go to stderr through slog's default handler; log.Fatalf and the
// few remaining log.Printf in core stay unfiltered. --debug is an alias for
// --log-level debug and also adds file:line to every line.
func setupLogging(config *Configuration) error {
	level, err := parseLogLevel(config.LogLevel)
	if err != nil {
		return err
	}
	if config.DebugMode {
		level = slog.LevelDebug
	}
	if level == slog.LevelDebug {
		config.DebugMode = true
	}
	slog.SetLogLoggerLevel(level)
	if config.DebugMode {
		log.SetFlags(log.LstdFlags | log.Lshortfile)
	} else {
		log.SetFlags(log.LstdFlags)
	}
	return nil
}

// runBenchmark runs performance benchmarks
func runBenchmark(config *Configuration) {
	log.Printf("Running performance benchmark...")

	// This would run comprehensive benchmarks comparing:
	// 1. This ultra-fast server vs standard MCP
	// 2. Various cache sizes and parallel operation counts
	// 3. Different file sizes and operation types

	fmt.Printf("Benchmark results will be implemented in bench/ package\n")
	fmt.Printf("Run: cd bench && go run benchmark.go\n")
}
