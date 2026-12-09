package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mcp/filesystem-ultra/core"
)

// stripTrailingCommas removes commas that are immediately followed (after
// optional whitespace) by a closing } or ], outside of string literals.
// LLM-generated JSON frequently has this shape ({"a":1,} or [1,2,]) and
// encoding/json rejects it. Commas inside strings are preserved.
func stripTrailingCommas(s string) string {
	var buf strings.Builder
	buf.Grow(len(s))
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			buf.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inString {
			buf.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '"' {
			inString = !inString
			buf.WriteByte(ch)
			continue
		}
		if ch == ',' && !inString {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue // drop the trailing comma
			}
		}
		buf.WriteByte(ch)
	}
	return buf.String()
}

func sanitizeEditsJSON(s string) string {
	var buf strings.Builder
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			buf.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inString {
			buf.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '"' {
			inString = !inString
		}
		if ch == '\n' && inString {
			buf.WriteString("\\n")
			continue
		}
		if ch == '\r' && inString {
			buf.WriteString("\\r")
			continue
		}
		if ch == '\t' && inString {
			buf.WriteString("\\t")
			continue
		}
		buf.WriteByte(ch)
	}
	return buf.String()
}

// multiEditStructured builds the structured payload for a multi_edit response
// (new point 3), mirroring editStructured for the single-edit path.
func multiEditStructured(path string, r *core.MultiEditResult) map[string]any {
	path = responsePath(path)
	m := map[string]any{
		"path":             path,
		"successful_edits": r.SuccessfulEdits,
		"total_edits":      r.TotalEdits,
		"lines_added":      r.LinesAdded,
		"lines_removed":    r.LinesRemoved,
		"total_lines":      r.TotalLines,
	}
	if r.NewHash != "" {
		m["content_hash"] = r.NewHash
	}
	if r.BackupID != "" {
		m["backup_id"] = r.BackupID
	}
	if r.RiskWarning != "" {
		m["risk_warning"] = r.RiskWarning
	}
	if r.StructureWarning != "" {
		m["structure_warning"] = r.StructureWarning
	}
	if r.Integrity != nil {
		m["integrity"] = r.Integrity.Verification
	}
	return markApplied(m)
}

// multiEditCommittedResult builds the error result for a panic that happened
// after the edits were already written to disk: the applied state and the undo
// receipt must survive the failure.
func multiEditCommittedResult(path string, result *core.MultiEditResult, recovered any) *mcp.CallToolResult {
	msg := fmt.Sprintf("MODIFIED %s | edits committed; response formatting failed: %v. Do not replay the edit.", path, recovered)
	if result == nil {
		return mcp.NewToolResultError(msg)
	}
	if result.BackupID != "" {
		msg += " | UNDO:" + result.BackupID
	}
	res := mcp.NewToolResultStructured(attachMessage(multiEditStructured(path, result), msg), msg)
	res.IsError = true
	return res
}

// recoverMultiEditPresentation is installed only after a committed edit.
// Keep the applied state and undo receipt if optional response rendering panics.
func recoverMultiEditPresentation(path string, result *core.MultiEditResult, response **mcp.CallToolResult, responseErr *error) {
	if recovered := recover(); recovered != nil {
		*response = multiEditCommittedResult(path, result, recovered)
		*responseErr = nil
	}
}

// multi_edit panics must not escape to the SDK recovery middleware: that only
// reports "panic recovered in multi_edit tool handler", with no path and no
// hint about the file state. recoverMultiEditPanic is the handler's own
// deferred function and turns the panic into a structured error.
//
// phase says how far the call got, so the message never lies about the disk:
//
//	""          nothing ran yet; this call did not touch the file.
//	"editing"   engine.MultiEdit was running; the file may be half-written.
//	"preview"   dry run; nothing was written.
//	"committed" the edits landed; the undo receipt must be preserved.
func recoverMultiEditPanic(path, phase string, result *core.MultiEditResult, response **mcp.CallToolResult, responseErr *error) {
	recovered := recover()
	if recovered == nil {
		return
	}
	if phase == "committed" {
		*response = multiEditCommittedResult(path, result, recovered)
		*responseErr = nil
		return
	}
	var msg string
	if phase == "editing" {
		msg = fmt.Sprintf("FAILED %s | multi_edit aborted by an internal error while applying the edits: %v. The file may be partially modified: verify it with read_file (and the backup list) before retrying.", path, recovered)
	} else {
		msg = fmt.Sprintf("FAILED %s | multi_edit aborted by an internal error before any edit was applied: %v. The file was not modified by this call. Re-read it and retry.", path, recovered)
	}
	*response = mcp.NewToolResultError(msg)
	*responseErr = nil
}

// registerBatchTools registers multi_edit, batch_operations, backup
func registerBatchTools(reg *toolRegistry) {
	engine := reg.engine

	// ============================================================================
	// 12. multi_edit — Multi-edit (unchanged)
	// ============================================================================
	multiEditTool := mcp.NewTool("multi_edit",
		mcp.WithTitleAnnotation("Multi Edit"),
		mcp.WithRawOutputSchema(multiEditOutputSchema),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription("multi_edit — Apply multiple edits to a single file on the real host filesystem (the user's actual disk, e.g. C:\\, D:\\, /mnt/...). "+
			"Use multi_edit for ALL multi-edit operations — never use the runtime's built-in edit tools for host paths; those may target a different sandbox. "+
			"After a successful mutation, verify independently with get_file_info/list_directory and read_file when content matters. "+
			"Atomically applies all replacements. Auto-backup with undo. "+
			"Related: edit_file (single edit), read_file, search_files, batch_operations."),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to the file to edit")),
		mcp.WithArray("edits", mcp.Description("Native array of edits: [{\"old_text\":\"...\",\"new_text\":\"...\"}, ...]. Legacy adapter: edits_json."),
			mcp.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"old_text":   map[string]any{"type": "string"},
					"new_text":   map[string]any{"type": "string"},
					"old_str":    map[string]any{"type": "string"},
					"new_str":    map[string]any{"type": "string"},
					"old_string": map[string]any{"type": "string"},
					"new_string": map[string]any{"type": "string"},
				},
			})),
		mcp.WithString("edits_json", mcp.Description("JSON array of edits: [{\"old_text\": \"...\", \"new_text\": \"...\"}, ...]. Also accepts old_str/new_str and old_string/new_string as aliases. Provide edits or edits_json, not conflicting both.")),
		mcp.WithBoolean("force", mcp.Description("Force operation even if CRITICAL risk (default: false)")),
		mcp.WithBoolean("tolerant_whitespace", mcp.Description("Apply tolerant_whitespace semantics to all edits in the batch (1 tab = 4 spaces, CRLF = LF). Default: false.")),
		mcp.WithBoolean("dry_run", mcp.Description("Preview changes without writing to disk. Default: false.")),
		mcp.WithString("diff_format", mcp.Description("Omitted: one-line summary + UNDO, no diff body. \"auto\"/\"full\"/\"summary\" include a diff. \"stat\" is \"+added -removed\". \"none\" is no diff."), mcp.Enum("auto", "full", "summary", "stat", "none")),
		mcp.WithString("expected_hash", mcp.Description("Optional. The content_hash from the last read_file (full, range, head/tail, base64, and per-file batch entries). If the file's current hash doesn't match, the multi_edit is rejected so the model can re-read first. Same OCC token as edit_file, atomic over the whole batch.")),
		mcp.WithBoolean("strict", mcp.Description("Opt-in strict matching: no implicit fallbacks. Default: false.")),
		mcp.WithNumber("expected_matches", mcp.Description("If set, each old_text must match exactly this many times.")),
	)
	applyAuthTraceSchema(&multiEditTool)
	reg.addTool(multiEditTool, auditWrap(engine, "multi_edit", func(ctx context.Context, request mcp.CallToolRequest) (response *mcp.CallToolResult, responseErr error) {
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid path: %v", err)), nil
		}
		// A panic in any phase of this handler must stay inside the tool: the
		// SDK recovery middleware only reports "panic recovered in multi_edit
		// tool handler". The phase markers below tell the recovery whether the
		// file was touched before the failure.
		multiEditPhase := ""
		var multiEditResult *core.MultiEditResult
		defer func() {
			recoverMultiEditPanic(path, multiEditPhase, multiEditResult, &response, &responseErr)
		}()
		if denied := enforcePolicy(engine, core.OpWrite, path); denied != nil {
			return denied, nil
		}

		args, _ := request.Params.Arguments.(map[string]interface{})
		editsJSON := ""
		if args != nil {
			if s, ok := args["edits_json"].(string); ok {
				editsJSON = sanitizeEditsJSON(s)
				if stripped := stripTrailingCommas(editsJSON); stripped != editsJSON {
					editsJSON = stripped
				}
			}
		}
		var nativeEdits any
		if args != nil {
			nativeEdits = args["edits"]
		}
		edits, err := core.DecodeDual[[]core.MultiEditOperation](nativeEdits, editsJSON, "edits", "edits_json")
		if err != nil {
			return pathErrorResult(errCodeInvalidParams, err.Error(), path, nil, "pass edits as an array of objects {old_text, new_text}"), nil
		}
		if len(edits) == 0 {
			return mcp.NewToolResultError("edits array cannot be empty"), nil
		}

		// Extract force, dry_run, diff_format, and expected_hash parameters
		force := false
		dryRun := false
		tolerantWhitespace := false
		expectedHash := ""
		diffFormat := diffFormatArg(args)
		if args != nil {
			if f, ok := args["force"].(bool); ok {
				force = f
			}
			if dr, ok := args["dry_run"].(bool); ok {
				dryRun = dr
			}
			if tw, ok := args["tolerant_whitespace"].(bool); ok {
				tolerantWhitespace = tw
			}
			if eh, ok := args["expected_hash"].(string); ok {
				expectedHash = eh
			}
		}
		strict := false
		var expectedMatches *int
		if args != nil {
			if s, ok := args["strict"].(bool); ok {
				strict = s
			}
			if em, ok := args["expected_matches"].(float64); ok {
				n := int(em)
				expectedMatches = &n
			}
		}
		ctx = core.WithEditPolicy(ctx, core.EditPolicy{Strict: strict, ExpectedMatches: expectedMatches})

		// Execute multi-edit
		// Fix #4 (v4.5.26): emit a non-blocking [STALE_READ] hint if no
		// read_file happened on this path in the current session. The proxy log
		// shows ~36 multi_edit failures per month caused by the model reusing
		// an old `old_text` after intervening edits — a classic stale-read loop.
		// edit_file already does this; multi_edit was missing parity.
		var staleWarning string
		normPath := core.NormalizePath(path)
		if info, statErr := os.Stat(normPath); statErr == nil {
			// A unique exact old_text is itself proof the anchor is current.
			// STALE_READ on that case is noise.
			if !editsMatchOnce(normPath, edits) {
				editSignal := core.CheckEditOp(normPath, "", info.Size(), expectedHash != "")
				if editSignal.Status == core.FeedbackWarn && editSignal.Pattern == core.PatternStaleRead {
					staleWarning = "\n⚠️  [STALE_READ] " + editSignal.Message +
						"\n   → " + editSignal.Suggestion +
						"\n   (multi_edit will still run — re-read once to silence this warning.)"
				}
			}
		}
		if expectedHash == "" {
			if raw, rerr := os.ReadFile(normPath); rerr == nil {
				currentHash := contentHashBytes(raw)
				if occSignal := core.CheckAutoOCC(normPath, currentHash); occSignal.Status != core.FeedbackOK {
					core.SetFeedback(ctx, occSignal)
					if occSignal.BlockOp {
						return hashRequiredResult(path, currentHash), nil
					}
					staleWarning += "\n⚠ " + occSignal.Message
				}
			}
		}
		ctx = core.WithExpectedHash(ctx, expectedHash)
		multiEditPhase = "editing"
		result, err := engine.MultiEdit(ctx, path, edits, force, dryRun, tolerantWhitespace, expectedHash)
		if err != nil {
			var occ *core.OCCMismatchError
			if errors.As(err, &occ) {
				return occMismatchResult("stale edit: file content changed since expected_hash", path,
					occ.Expected, occ.Actual, occ.Conflict), nil
			}
			if result != nil {
				errMsg := fmt.Sprintf("Multi-edit ROLLED BACK (file unchanged): %v\n", err)
				errMsg += fmt.Sprintf("Applied (not written): %d, Failed: %d, Skipped: %d of %d total\n",
					result.SuccessfulEdits, result.FailedEdits, result.SkippedEdits, result.TotalEdits)
				for _, detail := range result.EditDetails {
					switch detail.Status {
					case core.EditStatusApplied:
						errMsg += fmt.Sprintf("  edit %d: would apply (not written)\n", detail.Index+1)
					case core.EditStatusFailed:
						errMsg += fmt.Sprintf("  edit %d: FAILED — %s\n", detail.Index+1, detail.Error)
					case core.EditStatusAmbiguous:
						errMsg += fmt.Sprintf("  edit %d: AMBIGUOUS — %s\n", detail.Index+1, detail.Error)
					case core.EditStatusAlreadyPresent:
						errMsg += fmt.Sprintf("  edit %d: already present\n", detail.Index+1)
					default:
						cause := detail.Error
						if cause == "" {
							cause = string(detail.Status)
						}
						errMsg += fmt.Sprintf("  edit %d: %s — %s\n", detail.Index+1, detail.Status, cause)
					}
				}
				if result.BackupID != "" {
					errMsg += fmt.Sprintf("Backup: %s (original file is safe)\n", result.BackupID)
				} else {
					errMsg += "No backup created — file was never written.\n"
				}
				errMsg += "Fix the failing old_text and retry. Use read_file to get exact text."
				if staleWarning != "" {
					errMsg += staleWarning
				}
				return mcp.NewToolResultError(errMsg), nil
			}
			errPlain := fmt.Sprintf("Multi-edit error: %v", err) + filesystemMismatchSuffix(err)
			if staleWarning != "" {
				errPlain += staleWarning
			}
			return mcp.NewToolResultError(errPlain), nil
		}

		// A dry run writes nothing: a panic in the preview must say so.
		multiEditPhase = "preview"

		// Bug #32: dry_run response format for multi_edit.
		// Must return StructuredContent (parity with edit_file dry_run):
		// multi_edit declares an outputSchema, and strict MCP clients reject
		// plain-text results on schema-declared tools ("Tool execution failed").
		if dryRun {
			diffText := core.RenderDiff(result.OriginalContent, result.FinalContent, path, diffFormat)
			currentHash := contentHashBytes([]byte(result.OriginalContent))
			predictedHash := contentHashBytes([]byte(result.FinalContent))
			linesNote := result.LinesAffected
			if linesNote <= 0 {
				linesNote = core.CountLines(result.OriginalContent)
			}
			if engine.IsCompactMode() {
				msg := fmt.Sprintf("DRY RUN: %d edits would be applied, %d lines affected",
					result.SuccessfulEdits, linesNote)
				if result.RiskWarning != "" {
					msg += result.RiskWarning
				}
				msg += fmt.Sprintf("\ncurrent_hash: %s\npredicted_hash: %s", currentHash, predictedHash)
				if diffText != "" {
					msg += "\n" + diffText
				}
				msg += "\nNo changes were written to disk"
				return mcp.NewToolResultStructured(attachMessage(markSimulated(multiEditStructured(path, result), currentHash, predictedHash), msg), msg), nil
			}
			msg := fmt.Sprintf("DRY RUN — No changes made\nFile: %s\nWould apply: %d edits\nLines affected: %d\ncurrent_hash: %s\npredicted_hash: %s",
				responsePath(path), result.SuccessfulEdits, linesNote, currentHash, predictedHash)
			if note := diskPathNote(path); note != "" {
				msg += "\n" + note
			}
			if result.RiskWarning != "" {
				msg += result.RiskWarning
			}
			if diffText != "" {
				msg += "\n" + diffText
			}
			return mcp.NewToolResultStructured(attachMessage(markSimulated(multiEditStructured(path, result), currentHash, predictedHash), msg), msg), nil
		}

		// The edits are on disk from here on: a later panic must keep the undo
		// receipt instead of claiming the file was never touched.
		multiEditPhase = "committed"
		multiEditResult = result

		// Update backup chain for undo step-through
		if result.BackupID != "" {
			engine.SetCurrentBackupID(path, result.BackupID)
		}
		// New point 4: track our own write so auto-OCC won't flag it as an
		// external change on the next edit (disk ground truth — same rationale
		// as edit_file, feedback 2026-08-05 BUG 2).
		core.RefreshKnownHashes([]string{core.NormalizePath(path)})

		// Format result (Bug #17: added SkippedEdits and EditDetails)
		if engine.IsCompactMode() {
			msg := ""
			applied := result.SuccessfulEdits
			skipped := result.SkippedEdits
			failed := result.FailedEdits
			total := result.TotalEdits

			if failed > 0 {
				msg = fmt.Sprintf("M %s | %d/%d@+%d-%d | %dL | ERRORS:%d", path, applied+skipped, total, result.LinesAdded, result.LinesRemoved, result.TotalLines, failed)
			} else if skipped > 0 {
				msg = fmt.Sprintf("M %s | %d/%d@+%d-%d | %dL | skip:%d", path, applied, total, result.LinesAdded, result.LinesRemoved, result.TotalLines, skipped)
			} else {
				msg = fmt.Sprintf("M %s | %d@+%d-%d | %dL", path, applied, result.LinesAdded, result.LinesRemoved, result.TotalLines)
			}
			if result.BackupID != "" {
				// Truncate to timestamp only (12 chars) for display
				shortID := result.BackupID
				if len(shortID) > 12 {
					shortID = shortID[:12]
				}
				msg += fmt.Sprintf(" | UNDO:%s", shortID)

				// Show parent chain if exists
				if info, err := engine.GetBackupManager().GetBackupInfo(result.BackupID); err == nil && info.PreviousBackupID != "" {
					parentShort := info.PreviousBackupID
					if len(parentShort) > 12 {
						parentShort = parentShort[:12]
					}
					msg += fmt.Sprintf(" | chain:%s", parentShort)
				}
			}
			if result.RiskWarning != "" {
				msg += " | " + strings.TrimPrefix(result.RiskWarning, "⚠️ ")
			}
			if result.StructureWarning != "" {
				msg += "\n" + result.StructureWarning
			}
			// Fix #4 (v4.5.26): append non-blocking stale-read hint on success too.
			if staleWarning != "" {
				msg += staleWarning
			}
			msg += syntaxWarning(normPath, []byte(result.OriginalContent), []byte(result.FinalContent))
			if wantEditDiff(args) {
				if diffText := core.RenderDiff(result.OriginalContent, result.FinalContent, path, diffFormat); diffText != "" {
					msg += "\n" + diffText
				}
			}
			return mcp.NewToolResultStructured(attachMessage(attachParentBackup(multiEditStructured(path, result), engine, result.BackupID), msg), msg), nil
		}

		// Verbose format: single line summary + optional sections
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("M %s | %d/%d edits | +%d -%d | %dL\n", responsePath(path), result.SuccessfulEdits, result.TotalEdits, result.LinesAdded, result.LinesRemoved, result.TotalLines))
		if note := diskPathNote(path); note != "" {
			sb.WriteString(note + "\n")
		}
		if result.BackupID != "" {
			sb.WriteString(fmt.Sprintf("✓ UNDO:%s", result.BackupID))
			// Show parent chain if exists
			if info, err := engine.GetBackupManager().GetBackupInfo(result.BackupID); err == nil && info.PreviousBackupID != "" {
				sb.WriteString(fmt.Sprintf(" ← chain:%s", info.PreviousBackupID))
			}
			sb.WriteString("\n")
		}
		if result.SkippedEdits > 0 {
			sb.WriteString(fmt.Sprintf("  skip: %d already present\n", result.SkippedEdits))
		}
		if result.FailedEdits > 0 {
			sb.WriteString(fmt.Sprintf("  fail: %d\n", result.FailedEdits))
		}

		// Fix #4 (v4.5.26): stale-read hint on success path (verbose format)
		if staleWarning != "" {
			sb.WriteString(staleWarning)
			sb.WriteString("\n")
		}
		if warn := syntaxWarning(normPath, []byte(result.OriginalContent), []byte(result.FinalContent)); warn != "" {
			sb.WriteString(warn)
			sb.WriteString("\n")
		}

		if len(result.EditDetails) > 0 {
			sb.WriteString("\nEdit details:\n")
			for _, detail := range result.EditDetails {
				switch detail.Status {
				case core.EditStatusApplied:
					sb.WriteString(fmt.Sprintf("  edit %d: applied (confidence: %s)\n", detail.Index+1, detail.MatchConfidence))
				case core.EditStatusAlreadyPresent:
					sb.WriteString(fmt.Sprintf("  edit %d: already present (subsumed by prior edit)\n", detail.Index+1))
				case core.EditStatusAmbiguous:
					sb.WriteString(fmt.Sprintf("  edit %d: AMBIGUOUS — old_text not in original but new_text present\n", detail.Index+1))
				case core.EditStatusFailed:
					sb.WriteString(fmt.Sprintf("  edit %d: FAILED - %s\n", detail.Index+1, detail.Error))
				}
			}
		}

		if len(result.Errors) > 0 {
			sb.WriteString("\nErrors:\n")
			for _, errMsg := range result.Errors {
				sb.WriteString(fmt.Sprintf("  - %s\n", errMsg))
			}
		}

		if result.RiskWarning != "" {
			sb.WriteString(result.RiskWarning)
		}

		if wantEditDiff(args) {
			if diffText := core.RenderDiff(result.OriginalContent, result.FinalContent, path, diffFormat); diffText != "" {
				sb.WriteString(diffText)
				if !strings.HasSuffix(diffText, "\n") {
					sb.WriteString("\n")
				}
			}
		}

		// Append file integrity verification result for HIGH/CRITICAL operations
		if result.Integrity != nil {
			inv := result.Integrity
			if inv.Verification == "OK" {
				sb.WriteString(fmt.Sprintf("✓ integrity:%s|%dL|%dB\n", inv.Hash[:min(8, len(inv.Hash))], inv.Lines, inv.SizeBytes))
			} else if inv.Verification == "WARNING" {
				sb.WriteString(fmt.Sprintf("⚠️ integrity:WARNING | %s\n", inv.Warning))
			} else {
				sb.WriteString(fmt.Sprintf("✗ integrity:ERROR | %s\n", inv.Warning))
			}
		}

		// Point 2: structural balance warning (delimiter imbalance introduced by these edits)
		if result.StructureWarning != "" {
			sb.WriteString(result.StructureWarning + "\n")
		}

		// Annotate audit log with backup chain and integrity info
		if result.BackupID != "" {
			prevID := ""
			if info, err := engine.GetBackupManager().GetBackupInfo(result.BackupID); err == nil {
				prevID = info.PreviousBackupID
			}
			core.SetBackupID(ctx, result.BackupID, prevID)
		}
		if result.Integrity != nil {
			core.SetIntegrityStatus(ctx, result.Integrity.Verification, result.Integrity.Warning)
		}

		return mcp.NewToolResultStructured(attachMessage(attachParentBackup(multiEditStructured(path, result), engine, result.BackupID), sb.String()), sb.String()), nil
	}))

	// ============================================================================
	// 13. batch_operations — Batch operations (enhanced: + pipeline_json + rename_json)
	// ============================================================================
	batchOpsTool := mcp.NewTool("batch_operations",
		mcp.WithTitleAnnotation("Batch Operations"),
		mcp.WithRawOutputSchema(batchOperationsOutputSchema),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription("batch_operations — Execute atomic file operations (write, edit, search_and_replace, copy, move, delete, create_dir, extract) on the real host filesystem (the user's actual disk, e.g. C:\\, D:\\, /mnt/...). "+
			"extract moves lines [start_line,end_line] from source to destination atomically (bytes written == bytes deleted). "+
			"Use batch_operations for ALL batch/atomic operations on the host disk — never use the runtime's built-in tools for host paths. "+
			"Supports pipelines, rename, dry_run, rollback on error. Native objects: request, pipeline, rename (legacy adapters: request_json, pipeline_json, rename_json). "+
			"Related: edit_file (single edit), multi_edit (multi-edit one file), search_files, backup."),
		mcp.WithObject("request", mcp.Description("Native batch request. Fields: operations (array; types write, edit, search_and_replace, copy, move, delete, create_dir, extract), atomic (bool; recover on error, not crash-durable), create_backup (bool), validate_only (bool), operation_id + retry_contract:\"e3-v1\" (opt-in, 24h receipts; prefix from this receipt namespace; persist across restart with --receipt-dir). extract fields: source, destination, start_line, end_line, append (bool). atomic create_dir is rejected (directories are not journaled; use create_directory or a non-atomic batch). Legacy adapter: request_json."), mcp.AdditionalProperties(true)),
		mcp.WithString("request_json", mcp.Description("Legacy JSON-string adapter for request. Prefer the native request object.")),
		mcp.WithObject("pipeline", mcp.Description("Native pipeline. Fields: name, steps, and optional flags (dry_run, force, stop_on_error, create_backup, verbose, parallel, operation_id, retry_contract:\"e3-v1\" persist with --receipt-dir). Rollback is journal-based (complete/partial/failed); it does not blindly restore backups over later writers. Legacy adapter: pipeline_json."), mcp.AdditionalProperties(true)),
		mcp.WithString("pipeline_json", mcp.Description("Legacy JSON-string adapter for pipeline. Prefer the native pipeline object.")),
		mcp.WithObject("rename", mcp.Description("Native batch rename. Fields: path, mode, find, replace, prefix, suffix, pattern, extension, start_number, padding, recursive, file_pattern, preview, case_sensitive. Legacy adapter: rename_json."), mcp.AdditionalProperties(true)),
		mcp.WithString("rename_json", mcp.Description("Legacy JSON-string adapter for rename. Prefer the native rename object.")),
	)
	applyAuthTraceSchema(&batchOpsTool)
	reg.addTool(batchOpsTool, auditWrap(engine, "batch_operations", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		pipelineJSON := ""
		renameJSON := ""
		requestJSON := ""
		var nativePipeline, nativeRename, nativeRequest any
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			if pj, ok := args["pipeline_json"].(string); ok {
				pipelineJSON = pj
			}
			if rj, ok := args["rename_json"].(string); ok {
				renameJSON = rj
			}
			if rq, ok := args["request_json"].(string); ok {
				requestJSON = rq
			}
			nativePipeline = args["pipeline"]
			nativeRename = args["rename"]
			nativeRequest = args["request"]
		}
		pipelineReq, hasPipeline, err := core.DecodeDualOptional[core.PipelineRequest](nativePipeline, pipelineJSON, "pipeline", "pipeline_json")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		batchRenameReq, hasRename, err := core.DecodeDualOptional[core.BatchRenameRequest](nativeRename, renameJSON, "rename", "rename_json")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		batchReq, hasRequest, err := core.DecodeDualOptional[core.BatchRequest](nativeRequest, requestJSON, "request", "request_json")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		families := 0
		if hasPipeline {
			families++
		}
		if hasRename {
			families++
		}
		if hasRequest {
			families++
		}
		if families > 1 {
			return mcp.NewToolResultError("incompatible batch payload: provide only one of request/request_json, pipeline/pipeline_json, or rename/rename_json"), nil
		}
		if families == 0 {
			return mcp.NewToolResultError("One of request, request_json, pipeline, pipeline_json, rename, or rename_json is required"), nil
		}

		if hasPipeline {

			executor := core.NewPipelineExecutor(engine)
			result, err := executor.Execute(ctx, pipelineReq)
			if err != nil && result == nil {
				return mcp.NewToolResultError(fmt.Sprintf("Pipeline execution failed: %v", err)), nil
			}

			responseText := formatPipelineResult(result, engine.IsCompactMode())
			return structuredOrError(result.Success, batchFromPipeline(result, responseText), responseText), nil
		}

		if hasRename {
			result, err := engine.BatchRenameFiles(ctx, batchRenameReq)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Batch rename error: %v", err)), nil
			}

			resultText := core.FormatBatchRenameResult(result, engine.IsCompactMode())
			return structuredOrError(result.Success || result.Preview, batchFromRename(result, resultText), resultText), nil
		}

		if batchReq.Operations == nil || len(batchReq.Operations) == 0 {
			return mcp.NewToolResultError("operations array is required and cannot be empty"), nil
		}

		batchManager := core.NewBatchOperationManager("", 10)
		batchManager.SetBackupManager(engine.GetBackupManager())
		batchManager.SetEngine(engine)
		result := batchManager.ExecuteBatchContext(ctx, batchReq)

		resultText := formatBatchResult(result)
		return structuredOrError(result.Success, batchFromResult(result, resultText), resultText), nil
	}))

	// ============================================================================
	// 14. project_replace — Project-wide find/replace in one call
	// ============================================================================
	projectReplaceTool := mcp.NewTool("project_replace",
		mcp.WithTitleAnnotation("Project Replace"),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription("project_replace — Find and replace across a project tree, or the same find/replace on an explicit paths list, in one call. "+
			"preview:true is the global dry_run. Replaces N multi_edit calls. Creates one backup. "+
			"Related: multi_edit (single file), edit_file (one edit), search_files (discovery)."),
		mcp.WithString("path", mcp.Required(), mcp.Description("Root directory to scan (WSL or Windows format)")),
		mcp.WithString("find", mcp.Required(), mcp.Description("Text or regex pattern to find")),
		mcp.WithString("replace", mcp.Required(), mcp.Description("Replacement text")),
		mcp.WithBoolean("literal", mcp.Description("If true, find is literal text (default); if false, find is regex")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive matching (default: true)")),
		mcp.WithString("file_types", mcp.Description("Comma-separated file extensions to include (e.g. '.php,.html')")),
		mcp.WithString("include_paths", mcp.Description("JSON array of glob patterns to include")),
		mcp.WithArray("paths", mcp.WithStringItems(), mcp.Description("Explicit files to edit (skips the tree walk). Same find/replace on each. Relative to path or absolute.")),
		mcp.WithString("exclude_paths", mcp.Description("JSON array of glob patterns to exclude (e.g. 'jotajotape/**')")),
		mcp.WithBoolean("preview", mcp.Description("Preview changes without writing (default: false)")),
		mcp.WithBoolean("create_backup", mcp.Description("Create single consolidated backup (default: true)")),
		mcp.WithBoolean("parallel", mcp.Description("Process files in parallel (default: true)")),
		mcp.WithNumber("max_files", mcp.Description("Maximum files to process (safety cap, default: 1000)")),
		mcp.WithBoolean("force", mcp.Description("Required to APPLY a HIGH/CRITICAL-risk batch (default: false). Without it, a HIGH/CRITICAL call is a pure preview: nothing is written and the result is marked BLOCKED.")),
		mcp.WithString("detail", mcp.Description("summary|normal|full. summary/normal compact: counters only. full: include the per-file list. Verbose normal caps at 20 files; full lists all (cap 200)."), mcp.Enum("summary", "normal", "full")),
	)
	reg.addTool(projectReplaceTool, auditWrap(engine, "project_replace", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid path: %v", err)), nil
		}

		find, err := request.RequireString("find")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid find: %v", err)), nil
		}

		replace := ""
		if r, ok := request.GetArguments()["replace"].(string); ok {
			replace = r
		}

		args := request.GetArguments()
		literal := true
		if l, ok := args["literal"].(bool); ok {
			literal = l
		}
		caseSensitive := true
		if cs, ok := args["case_sensitive"].(bool); ok {
			caseSensitive = cs
		}
		fileTypes := ""
		if ft, ok := args["file_types"].(string); ok {
			fileTypes = ft
		}
		preview := false
		if p, ok := args["preview"].(bool); ok {
			preview = p
		}
		createBackup := true
		if cb, ok := args["create_backup"].(bool); ok {
			createBackup = cb
		}
		parallel := true
		if par, ok := args["parallel"].(bool); ok {
			parallel = par
		}
		maxFiles := 1000
		if mf, ok := args["max_files"].(float64); ok {
			maxFiles = int(mf)
		}
		force := false
		if f, ok := args["force"].(bool); ok {
			force = f
		}
		detail := parseDetailArg(args)

		// Parse include/exclude paths
		var includePaths, excludePaths []string
		if inc, ok := args["include_paths"].(string); ok && inc != "" {
			json.Unmarshal([]byte(inc), &includePaths)
		}
		if exc, ok := args["exclude_paths"].(string); ok && exc != "" {
			json.Unmarshal([]byte(exc), &excludePaths)
		}
		if v, ok := args["paths"]; ok && v != nil {
			decoded, decErr := core.DecodePaths(v)
			if decErr != nil {
				return mcp.NewToolResultError(decErr.Error()), nil
			}
			includePaths = append(includePaths, decoded...)
		}

		ctx = bindProgress(ctx, reg.server, request)
		result, err := engine.ProjectReplace(ctx, path, find, replace, literal, caseSensitive, fileTypes, includePaths, excludePaths, preview, createBackup, parallel, maxFiles, force)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("project_replace error: %v", err)), nil
		}

		// Format response. The status prefix is UNAMBIGUOUS about whether the
		// disk was touched: APPLIED (written), PREVIEW (not written) or
		// BLOCKED (risk gate refused, not written). The previous "PR ..." line
		// with a trailing "Use force=true to proceed" read as if the batch had
		// been refused when it had in fact already been applied — re-running
		// with force=true then double-applied the replacement.
		return mcp.NewToolResultText(formatProjectReplace(engine.IsCompactMode(), path, find, replace, result, detail)), nil
	}))

	// ============================================================================
	// 15. backup — Backup and recovery (enhanced: + restore action)
	// ============================================================================
	backupTool := mcp.NewTool("backup",
		mcp.WithTitleAnnotation("Backup & Restore"),
		mcp.WithRawOutputSchema(backupOutputSchema),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription("backup — Manage backups, restore, and undo. Actions: list, info, compare, cleanup, restore, undo_last, undo_chain, list_trash, restore_trash, purge_trash. "+
			"Auto-created before every edit_file/multi_edit. Soft-deleted files (delete_file) are managed via list_trash/restore_trash/purge_trash when --backup-dir is set. "+
			"Related: edit_file, batch_operations, analyze_operation, delete_file."),
		mcp.WithString("action", mcp.Description("Action: list (default), info, compare, cleanup, restore, undo_last, undo_chain, list_trash, restore_trash, purge_trash"), mcp.Enum("list", "info", "compare", "cleanup", "restore", "undo_last", "undo_chain", "list_trash", "restore_trash", "purge_trash")),
		mcp.WithString("backup_id", mcp.Description("Backup ID (required for info, compare, restore)")),
		mcp.WithString("sd_id", mcp.Description("Soft-delete ID (required for restore_trash)")),
		mcp.WithString("file_path", mcp.Description("File path for compare or selective restore")),
		mcp.WithNumber("limit", mcp.Description("Max backups to return for list (default: 20)")),
		mcp.WithString("filter_operation", mcp.Description("Filter by operation: edit, delete, batch, all")),
		mcp.WithString("filter_path", mcp.Description("Filter by file path (substring match)")),
		mcp.WithNumber("newer_than_hours", mcp.Description("Only backups newer than N hours")),
		mcp.WithNumber("older_than_days", mcp.Description("For cleanup/purge_trash: delete entries older than N days (default: 7)")),
		mcp.WithBoolean("dry_run", mcp.Description("For cleanup/restore/purge_trash: preview without executing (default: true for cleanup/purge_trash, false for restore)")),
		mcp.WithBoolean("preview", mcp.Description("For restore: show diff without restoring (default: false)")),
	)
	reg.addTool(backupTool, auditWrap(engine, "backup", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if engine.GetBackupManager() == nil {
			return mcp.NewToolResultError("Backup system not available"), nil
		}

		action := "list"
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			if a, ok := args["action"].(string); ok && a != "" {
				action = a
			}
		}

		switch action {
		case "list":
			limit := 20
			filterOp := "all"
			filterPath := ""
			newerThan := 0

			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if l, ok := args["limit"].(float64); ok {
					limit = int(l)
				}
				if f, ok := args["filter_operation"].(string); ok {
					filterOp = f
				}
				if f, ok := args["filter_path"].(string); ok {
					filterPath = f
				}
				if n, ok := args["newer_than_hours"].(float64); ok {
					newerThan = int(n)
				}
			}

			backups, err := engine.GetBackupManager().ListBackups(limit, filterOp, filterPath, newerThan)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to list backups: %v", err)), nil
			}

			var output strings.Builder
			output.WriteString(fmt.Sprintf("Available Backups (%d)\n", len(backups)))
			output.WriteString("---\n\n")

			for _, backup := range backups {
				output.WriteString(fmt.Sprintf("# %s\n", backup.BackupID))
				output.WriteString(fmt.Sprintf("   Time: %s (%s)\n", backup.Timestamp.Format("2006-01-02 15:04:05"), core.FormatAge(backup.Timestamp)))
				output.WriteString(fmt.Sprintf("   Operation: %s\n", backup.Operation))
				output.WriteString(fmt.Sprintf("   Files: %d (%s)\n", len(backup.Files), core.FormatSize(backup.TotalSize)))
				if backup.UserContext != "" {
					output.WriteString(fmt.Sprintf("   Context: %s\n", backup.UserContext))
				}
				output.WriteString("\n")
			}

			if len(backups) == 0 {
				output.WriteString("No backups found matching the criteria.\n")
			} else {
				output.WriteString("Use backup(action:\"restore\", backup_id:\"...\") to restore files\n")
				output.WriteString("Use backup(action:\"info\", backup_id:\"...\") for detailed information\n")
			}

			return backupResult(action, output.String(), map[string]any{"items": backupItems(backups)}), nil

		case "info":
			backupID, err := request.RequireString("backup_id")
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("backup_id is required: %v", err)), nil
			}

			info, err := engine.GetBackupManager().GetBackupInfo(backupID)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to get backup info: %v", err)), nil
			}

			var output strings.Builder
			output.WriteString(fmt.Sprintf("Backup Details: %s\n", info.BackupID))
			output.WriteString("---\n\n")
			output.WriteString(fmt.Sprintf("Timestamp: %s (%s)\n", info.Timestamp.Format("2006-01-02 15:04:05"), core.FormatAge(info.Timestamp)))
			output.WriteString(fmt.Sprintf("Operation: %s\n", info.Operation))
			if info.UserContext != "" {
				output.WriteString(fmt.Sprintf("Context: %s\n", info.UserContext))
			}
			output.WriteString(fmt.Sprintf("Total Size: %s\n", core.FormatSize(info.TotalSize)))
			output.WriteString(fmt.Sprintf("Files: %d\n\n", len(info.Files)))

			output.WriteString("Files in backup:\n")
			for i, file := range info.Files {
				if i >= 10 {
					output.WriteString(fmt.Sprintf("   ... and %d more files\n", len(info.Files)-10))
					break
				}
				output.WriteString(fmt.Sprintf("   - %s (%s)\n", file.OriginalPath, core.FormatSize(file.Size)))
			}

			output.WriteString(fmt.Sprintf("\nBackup Location: %s\n", engine.GetBackupManager().GetBackupPath(backupID)))

			return backupResult(action, output.String(), map[string]any{"backup_id": backupID}), nil

		case "compare":
			backupID, err := request.RequireString("backup_id")
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("backup_id is required: %v", err)), nil
			}

			filePath := ""
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if f, ok := args["file_path"].(string); ok {
					filePath = f
				}
			}
			if filePath == "" {
				return mcp.NewToolResultError("file_path is required for compare action"), nil
			}

			diff, err := engine.GetBackupManager().CompareWithBackup(backupID, filePath)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Comparison failed: %v", err)), nil
			}

			return backupResult(action, diff, map[string]any{"backup_id": backupID}), nil

		case "cleanup":
			olderThanDays := 7
			dryRun := true

			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if d, ok := args["older_than_days"].(float64); ok {
					olderThanDays = int(d)
				}
				if dr, ok := args["dry_run"].(bool); ok {
					dryRun = dr
				}
			}

			deletedCount, freedSpace, err := engine.GetBackupManager().CleanupOldBackups(olderThanDays, dryRun)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Cleanup failed: %v", err)), nil
			}

			var output strings.Builder
			if dryRun {
				output.WriteString("Dry Run - Preview of cleanup\n\n")
				output.WriteString(fmt.Sprintf("Would delete: %d backup(s)\n", deletedCount))
				output.WriteString(fmt.Sprintf("Would free: %s\n\n", core.FormatSize(freedSpace)))
				output.WriteString("Run with dry_run: false to actually delete backups\n")
			} else {
				output.WriteString("Cleanup completed\n\n")
				output.WriteString(fmt.Sprintf("Deleted: %d backup(s)\n", deletedCount))
				output.WriteString(fmt.Sprintf("Freed: %s\n", core.FormatSize(freedSpace)))
			}

			return backupResult(action, output.String(), nil), nil

		case "restore":
			backupID, err := request.RequireString("backup_id")
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("backup_id is required: %v", err)), nil
			}

			filePath := ""
			preview := false
			dryRun := false
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if f, ok := args["file_path"].(string); ok {
					filePath = f
				}
				if p, ok := args["preview"].(bool); ok {
					preview = p
				}
				if dr, ok := args["dry_run"].(bool); ok {
					dryRun = dr
				}
			}

			if preview {
				if filePath == "" {
					return mcp.NewToolResultError("preview mode requires file_path parameter"), nil
				}

				diff, err := engine.GetBackupManager().CompareWithBackup(backupID, filePath)
				if err != nil {
					return mcp.NewToolResultError(fmt.Sprintf("Failed to compare: %v", err)), nil
				}

				previewText := fmt.Sprintf("Preview - Changes to be restored:\n\n%s", diff)
				return backupResult(action, previewText, map[string]any{"backup_id": backupID}), nil
			}

			// Dry run for full restore preview
			if dryRun && filePath == "" {
				info, err := engine.GetBackupManager().GetBackupInfo(backupID)
				if err != nil {
					return mcp.NewToolResultError(fmt.Sprintf("Failed to get backup info: %v", err)), nil
				}

				var output strings.Builder
				output.WriteString(fmt.Sprintf("DRY RUN — Restore preview for backup: %s\n", backupID))
				output.WriteString(fmt.Sprintf("Operation: %s\n", info.Operation))
				output.WriteString(fmt.Sprintf("Files to restore: %d\n\n", len(info.Files)))

				for _, file := range info.Files {
					output.WriteString(fmt.Sprintf("   - %s (size: %d bytes, hash: %s)\n",
						file.OriginalPath, file.Size, file.Hash[:min(8, len(file.Hash))]))
				}
				output.WriteString("\nRun without dry_run:true to execute restore")
				return backupResult(action, output.String(), nil), nil
			}

			// Actual restore
			restoredFiles, preRestoreID, err := engine.GetBackupManager().RestoreBackup(backupID, filePath, true)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to restore: %v", err)), nil
			}
			core.RefreshKnownHashes(restoredFiles)

			var output strings.Builder
			output.WriteString("Restore completed successfully\n\n")
			output.WriteString(fmt.Sprintf("Restored from backup: %s\n", backupID))
			output.WriteString(fmt.Sprintf("Restored %d file(s):\n", len(restoredFiles)))
			for _, file := range restoredFiles {
				output.WriteString(fmt.Sprintf("   - %s\n", file))
			}
			if preRestoreID != "" {
				output.WriteString(fmt.Sprintf("\nSafety backup (state before restore): %s\n", preRestoreID))
				output.WriteString(fmt.Sprintf("UNDO this restore: backup(action:\"restore\", backup_id:\"%s\")\n", preRestoreID))
			}

			return backupResult(action, output.String(), nil), nil

		case "undo_last":
			// Check for dry_run / preview first
			isDryRun := false
			isPreview := false
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if dr, ok := args["dry_run"].(bool); ok && dr {
					isDryRun = true
				}
				if p, ok := args["preview"].(bool); ok && p {
					isPreview = true
				}
			}

			// Get file_path if specified
			var targetFile string
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if fp, ok := args["file_path"].(string); ok && fp != "" {
					targetFile = fp
				}
			}

			// Try step-through undo via backup chain first
			if targetFile != "" {
				currentBackupID := engine.GetCurrentBackupID(targetFile)
				if currentBackupID != "" {
					info, err := engine.GetBackupManager().GetBackupInfo(currentBackupID)
					if err == nil {
						prevID := info.PreviousBackupID
						hasMore := prevID != ""
						restoredFiles := []string{targetFile}
						// Preview/dry-run: inspect the snapshot without restoring it.
						if isDryRun || isPreview {
							if _, err := engine.GetBackupManager().ReadBackupBytes(currentBackupID, targetFile); err != nil {
								return mcp.NewToolResultError(fmt.Sprintf("Failed to preview undo: %v", err)), nil
							}
							var output strings.Builder
							output.WriteString(fmt.Sprintf("Preview — Would undo step for: %s\n\n", targetFile))
							output.WriteString(fmt.Sprintf("Backup being reverted: %s\n", currentBackupID))
							output.WriteString(fmt.Sprintf("Files would be restored: %d\n", len(restoredFiles)))
							for _, file := range restoredFiles {
								output.WriteString(fmt.Sprintf("   - %s\n", file))
							}
							if hasMore {
								output.WriteString(fmt.Sprintf("\nPrevious backup in chain: %s\n", prevID))
							} else {
								output.WriteString("\nNo more undo available after this step\n")
							}
							output.WriteString("\nRun without preview/dry_run to execute undo\n")
							return backupResult(action, output.String(), nil), nil
						}

						restoredFiles, _, _, err = engine.GetBackupManager().RestorePreviousInChain(currentBackupID, targetFile)
						if err != nil {
							return mcp.NewToolResultError(fmt.Sprintf("Failed to undo: %v", err)), nil
						}

						// Update chain
						if prevID != "" {
							engine.SetCurrentBackupID(targetFile, prevID)
						} else {
							engine.ClearBackupID(targetFile)
						}
						core.RefreshKnownHashes(restoredFiles)

						var output strings.Builder
						output.WriteString(fmt.Sprintf("UNDO step — restored from backup %s\n\n", currentBackupID))
						output.WriteString(fmt.Sprintf("File: %s\n", targetFile))
						output.WriteString(fmt.Sprintf("Restored %d file(s):\n", len(restoredFiles)))
						for _, file := range restoredFiles {
							output.WriteString(fmt.Sprintf("   - %s\n", file))
						}
						if hasMore {
							output.WriteString(fmt.Sprintf("\nMore undo available. Previous backup: %s\n", prevID))
							output.WriteString("Run backup(action:\"undo_last\", file_path:\"...\", preview:true) to preview next step\n")
						} else {
							output.WriteString("\nNo more undo available — reached earliest backup in chain\n")
						}
						return backupResult(action, output.String(), nil), nil
					}
					return mcp.NewToolResultError(fmt.Sprintf("Failed to undo: %v", err)), nil
				}
			}

			// Fallback: find the most recent backup (old behavior)
			backups, err := engine.GetBackupManager().ListBackups(1, "all", "", 0)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to list backups: %v", err)), nil
			}
			if len(backups) == 0 {
				return mcp.NewToolResultError("No backups found. Nothing to undo."), nil
			}

			lastBackup := backups[0]

			if isDryRun || isPreview {
				var output strings.Builder
				output.WriteString(fmt.Sprintf("Preview — Last backup: %s\n", lastBackup.BackupID))
				output.WriteString(fmt.Sprintf("Time: %s (%s)\n", lastBackup.Timestamp.Format("2006-01-02 15:04:05"), core.FormatAge(lastBackup.Timestamp)))
				output.WriteString(fmt.Sprintf("Operation: %s\n", lastBackup.Operation))
				output.WriteString(fmt.Sprintf("Files: %d\n\n", len(lastBackup.Files)))
				for _, file := range lastBackup.Files {
					output.WriteString(fmt.Sprintf("   - %s\n", file.OriginalPath))
				}
				output.WriteString("\nRun without preview/dry_run to restore these files\n")
				return backupResult(action, output.String(), nil), nil
			}

			// Restore the last backup
			restoredFiles, preRestoreID, err := engine.GetBackupManager().RestoreBackup(lastBackup.BackupID, "", true)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to restore: %v", err)), nil
			}
			core.RefreshKnownHashes(restoredFiles)

			var output strings.Builder
			output.WriteString(fmt.Sprintf("UNDO completed — restored backup %s\n\n", lastBackup.BackupID))
			output.WriteString(fmt.Sprintf("Operation undone: %s\n", lastBackup.Operation))
			output.WriteString(fmt.Sprintf("Time of original edit: %s (%s)\n\n", lastBackup.Timestamp.Format("2006-01-02 15:04:05"), core.FormatAge(lastBackup.Timestamp)))
			output.WriteString(fmt.Sprintf("Restored %d file(s):\n", len(restoredFiles)))
			for _, file := range restoredFiles {
				output.WriteString(fmt.Sprintf("   - %s\n", file))
			}
			if preRestoreID != "" {
				output.WriteString(fmt.Sprintf("\nSafety backup (state before undo): %s\n", preRestoreID))
				output.WriteString(fmt.Sprintf("REDO (re-apply): backup(action:\"restore\", backup_id:\"%s\")\n", preRestoreID))
			}
			output.WriteString("\nA backup of the current state was created before restoring\n")
			return backupResult(action, output.String(), nil), nil

		case "undo_chain":
			// Show the undo chain for a file
			var targetFile string
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if fp, ok := args["file_path"].(string); ok && fp != "" {
					targetFile = fp
				}
			}

			if targetFile == "" {
				return mcp.NewToolResultError("file_path is required for undo_chain action"), nil
			}

			currentBackupID := engine.GetCurrentBackupID(targetFile)
			if currentBackupID == "" {
				emptyChain := fmt.Sprintf("No undo chain found for %s\nNo edits have been tracked for this file in this session.", targetFile)
				return backupResult(action, emptyChain, nil), nil
			}

			var output strings.Builder
			output.WriteString(fmt.Sprintf("Undo chain for: %s\n\n", targetFile))
			output.WriteString("Backups (newest → oldest):\n")

			visited := make(map[string]bool)
			backupID := currentBackupID
			step := 1
			for backupID != "" && !visited[backupID] {
				visited[backupID] = true
				info, err := engine.GetBackupManager().GetBackupInfo(backupID)
				if err != nil {
					break
				}
				arrow := "→ "
				if step == 1 {
					arrow = "● "
				}
				output.WriteString(fmt.Sprintf("  %s%s | %s | %s\n", arrow, backupID,
					info.Timestamp.Format("15:04:05"), info.Operation))
				backupID = info.PreviousBackupID
				step++
				if step > 100 {
					output.WriteString("  ... (possible cycle detected)\n")
					break
				}
			}

			output.WriteString("\nUse backup(action:\"undo_last\", file_path:\"...\") to step backward\n")
			return backupResult(action, output.String(), nil), nil

		case "list_trash":
			// Enumerate soft-deleted files in the trash (only works when
			// --backup-dir is configured; otherwise returns empty).
			limit := 50
			filterPath := ""
			olderThanDays := 0
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if l, ok := args["limit"].(float64); ok {
					limit = int(l)
				}
				if fp, ok := args["filter_path"].(string); ok {
					filterPath = fp
				}
				if od, ok := args["older_than_days"].(float64); ok {
					olderThanDays = int(od)
				}
			}

			entries, err := engine.GetBackupManager().ListTrash(limit, filterPath, olderThanDays)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to list trash: %v", err)), nil
			}

			var output strings.Builder
			output.WriteString(fmt.Sprintf("Trash entries (%d)\n", len(entries)))
			output.WriteString("---\n\n")
			for _, entry := range entries {
				output.WriteString(fmt.Sprintf("# %s\n", entry.SDID))
				output.WriteString(fmt.Sprintf("   Time: %s (%s)\n", entry.Timestamp.Format("2006-01-02 15:04:05"), core.FormatAge(entry.Timestamp)))
				output.WriteString(fmt.Sprintf("   Original: %s\n", entry.OriginalPath))
				output.WriteString(fmt.Sprintf("   Size: %s\n", core.FormatSize(entry.Size)))
				if entry.Hash != "" {
					output.WriteString(fmt.Sprintf("   Hash: %s\n", entry.Hash[:min(12, len(entry.Hash))]))
				}
				output.WriteString("\n")
			}
			if len(entries) == 0 {
				output.WriteString("No trash entries found.\n")
				if engine.GetBackupManager().GetBackupDir() == "" {
					output.WriteString("(Trash is only populated when --backup-dir is configured.)\n")
				}
			} else {
				output.WriteString("Use backup(action:\"restore_trash\", sd_id:\"...\") to restore\n")
				output.WriteString("Use backup(action:\"purge_trash\", older_than_days:N) to permanently delete old entries\n")
			}
			return backupResult(action, output.String(), nil), nil

		case "restore_trash":
			// Restore a soft-deleted file by its SD-ID. Validates the SD-ID
			// against path-traversal inside the BackupManager.
			sdID, err := request.RequireString("sd_id")
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("sd_id is required: %v", err)), nil
			}

			restoredPath, err := engine.GetBackupManager().RestoreTrash(sdID)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to restore: %v", err)), nil
			}
			core.RefreshKnownHashes([]string{restoredPath})

			var output strings.Builder
			output.WriteString("Trash restore completed successfully\n\n")
			output.WriteString(fmt.Sprintf("Restored from trash: %s\n", sdID))
			output.WriteString(fmt.Sprintf("File: %s\n", restoredPath))
			return backupResult(action, output.String(), nil), nil

		case "purge_trash":
			// Permanently delete trash entries older than olderThanDays.
			olderThanDays := 7
			dryRun := true
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if od, ok := args["older_than_days"].(float64); ok {
					olderThanDays = int(od)
				}
				if dr, ok := args["dry_run"].(bool); ok {
					dryRun = dr
				}
			}

			deletedCount, freedSpace, err := engine.GetBackupManager().PurgeTrash(olderThanDays, dryRun)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Purge trash failed: %v", err)), nil
			}

			var output strings.Builder
			if dryRun {
				output.WriteString("Dry Run - Preview of trash purge\n\n")
				output.WriteString(fmt.Sprintf("Would delete: %d trash entry/entries\n", deletedCount))
				output.WriteString(fmt.Sprintf("Would free: %s\n\n", core.FormatSize(freedSpace)))
				output.WriteString("Run with dry_run: false to actually purge trash\n")
			} else {
				output.WriteString("Trash purge completed\n\n")
				output.WriteString(fmt.Sprintf("Deleted: %d trash entry/entries\n", deletedCount))
				output.WriteString(fmt.Sprintf("Freed: %s\n", core.FormatSize(freedSpace)))
			}
			return backupResult(action, output.String(), nil), nil

		default:
			return mcp.NewToolResultError(fmt.Sprintf("Unknown action: %s. Valid: list, info, compare, cleanup, restore, undo_last, undo_chain, list_trash, restore_trash, purge_trash", action)), nil
		}
	}))
}

const projectReplaceFileListCap = 200

func editsMatchOnce(path string, edits []core.MultiEditOperation) bool {
	if len(edits) == 0 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := string(b)
	for _, ed := range edits {
		if ed.OldText == "" || strings.Count(content, ed.OldText) != 1 {
			return false
		}
	}
	return true
}

func formatProjectReplace(compact bool, path, find, replace string, result *core.ProjectReplaceResult, detail string) string {
	if result == nil {
		return "project_replace: empty result"
	}
	files := sortedProjectReplaceFiles(result.PerFileResults)
	if compact {
		status := "APPLIED"
		switch {
		case result.Blocked:
			status = "BLOCKED (no changes written)"
		case result.DryRun:
			status = "PREVIEW (no changes written)"
		}
		msg := fmt.Sprintf("%s: %s | find:'%s' | %d files | %d replacements", status, path, find, result.FilesChanged, result.TotalReplaced)
		if result.BackupID != "" {
			shortID := result.BackupID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			msg += fmt.Sprintf(" | UNDO:%s", shortID)
		}
		if result.RiskWarning != "" {
			msg += " | " + strings.TrimPrefix(result.RiskWarning, "⚠️ ")
		}
		if detail == detailFull && len(files) > 0 {
			msg += "\n" + formatProjectReplaceFileList(files, projectReplaceFileListCap, true)
		}
		return msg
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("project_replace: '%s' → '%s'\n", find, replace))
	sb.WriteString(fmt.Sprintf("Path: %s\n", path))
	switch {
	case result.Blocked:
		sb.WriteString("Status: BLOCKED (risk gate) — no changes written; re-run with force=true to apply\n")
	case result.DryRun:
		sb.WriteString("Status: PREVIEW — no changes written\n")
	default:
		sb.WriteString("Status: APPLIED — changes written to disk\n")
	}
	sb.WriteString(fmt.Sprintf("Files changed: %d\n", result.FilesChanged))
	sb.WriteString(fmt.Sprintf("Total replacements: %d\n", result.TotalReplaced))
	if result.BackupID != "" {
		sb.WriteString(fmt.Sprintf("✓ Backup/UNDO: %s\n", result.BackupID))
	}
	if result.RiskLevel != "" && result.RiskLevel != "LOW" {
		sb.WriteString(fmt.Sprintf("⚠️ Risk: %s\n", result.RiskLevel))
	}
	if result.RiskWarning != "" {
		sb.WriteString(result.RiskWarning + "\n")
	}
	if len(files) == 0 || detail == detailSummary {
		return sb.String()
	}
	sb.WriteString("\nPer-file results:\n")
	if detail == detailFull {
		sb.WriteString(formatProjectReplaceFileList(files, projectReplaceFileListCap, false))
		return sb.String()
	}
	const normalCap = 20
	if len(files) > normalCap {
		sb.WriteString(fmt.Sprintf("(Showing %d of %d files — pass detail:\"full\" for the rest)\n", normalCap, len(files)))
		sb.WriteString(formatProjectReplaceFileList(files[:normalCap], normalCap, false))
		return sb.String()
	}
	sb.WriteString(formatProjectReplaceFileList(files, normalCap, false))
	return sb.String()
}

func sortedProjectReplaceFiles(in []core.ProjectReplaceFileResult) []core.ProjectReplaceFileResult {
	out := append([]core.ProjectReplaceFileResult(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func formatProjectReplaceFileList(files []core.ProjectReplaceFileResult, limit int, compact bool) string {
	n := len(files)
	if limit > 0 && limit < n {
		n = limit
	}
	var sb strings.Builder
	for i := 0; i < n; i++ {
		if compact {
			fmt.Fprintf(&sb, "%s: %d\n", files[i].Path, files[i].Replaced)
			continue
		}
		fmt.Fprintf(&sb, "  %s: %d replacements\n", files[i].Path, files[i].Replaced)
	}
	if limit > 0 && len(files) > limit {
		fmt.Fprintf(&sb, "… %d more — pass detail:\"full\" or narrow file_types\n", len(files)-limit)
	}
	return sb.String()
}
