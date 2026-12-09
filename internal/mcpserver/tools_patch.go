package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mcp/filesystem-ultra/core"
)

func registerPatchTools(reg *toolRegistry) {
	engine := reg.engine

	diffTool := mcp.NewTool("diff_files",
		mcp.WithTitleAnnotation("Diff Files"),
		mcp.WithRawOutputSchema(diffFilesOutputSchema),
		mcp.WithDescription("diff_files — Unified diff between two paths, or a file vs its last backup (against:\"backup\"). normalize rewrites both sides in memory before compare; identical means original bytes match, equivalent means equal only after rules. A normalized diff is not an applicable patch. Related: apply_patch, backup, edit_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path_a", mcp.Description("Left/old path")),
		mcp.WithString("path_b", mcp.Description("Right/new path (required unless against=backup)")),
		mcp.WithString("path", mcp.Description("File to compare when against=backup")),
		mcp.WithString("against", mcp.Description("backup: compare path (or path_a) to last backup")),
		mcp.WithArray("normalize", mcp.Description("Rules applied to both sides before compare. Array of {pattern, replacement}. Does not modify files. Legacy: normalize_json."),
			mcp.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern":     map[string]any{"type": "string"},
					"replacement": map[string]any{"type": "string"},
				},
			})),
		mcp.WithString("normalize_json", mcp.Description("JSON array adapter for normalize: [{\"pattern\":\"idSub=[0-9]+\",\"replacement\":\"idSub=<ignored>\"}]")),
		mcp.WithNumber("offset", mcp.Description("1-based line offset into the diff. Use continuation.offset when the diff was cut.")),
		mcp.WithNumber("byte_offset", mcp.Description("Byte offset into that diff line when a line was cut. Pass it with offset.")),
	)
	reg.addTool(diffTool, auditWrap(engine, "diff_files", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, _ := request.Params.Arguments.(map[string]interface{})
		against, _ := args["against"].(string)
		offset, byteOffset := 0, 0
		if v, ok := args["offset"].(float64); ok {
			offset = int(v)
		}
		if v, ok := args["byte_offset"].(float64); ok {
			byteOffset = int(v)
		}
		pathA, _ := args["path_a"].(string)
		pathB, _ := args["path_b"].(string)
		path, _ := args["path"].(string)
		if pathA == "" {
			pathA = path
		}
		if pathA == "" {
			return mcp.NewToolResultError("path_a or path is required"), nil
		}
		pathA = core.NormalizePath(pathA)
		if !engine.IsPathAllowed(pathA) {
			return notAllowedResult(engine, pathA), nil
		}
		if denied := enforcePolicy(engine, core.OpRead, pathA); denied != nil {
			return denied, nil
		}

		var contentA, contentB []byte
		var err error
		nameB := pathB
		rules, ruleErr := parseNormalizeRules(args)
		if ruleErr != nil {
			return mcp.NewToolResultError(ruleErr.Error()), nil
		}
		if strings.EqualFold(against, "backup") {
			id := engine.GetCurrentBackupID(pathA)
			if id == "" || engine.GetBackupManager() == nil {
				return mcp.NewToolResultError("no backup in this session for " + pathA), nil
			}
			if len(rules) == 0 {
				cmp, err := engine.GetBackupManager().CompareWithBackup(id, pathA)
				if err != nil {
					return mcp.NewToolResultError(err.Error()), nil
				}
				bounded, cont, boundErr := boundDiffText(cmp, offset, byteOffset)
				if boundErr != nil {
					return mcp.NewToolResultError(boundErr.Error()), nil
				}
				payload := map[string]any{
					"status": statusOK, "path_a": pathA, "against": "backup", "message": bounded,
				}
				if cont != nil {
					payload["truncated"] = true
					payload["continuation"] = cont
					payload["status"] = statusTruncated
				}
				payload, text := fitDiffStructured(payload, cmp, offset, byteOffset, claudeSpillChars)
				return mcp.NewToolResultStructured(payload, text), nil
			}
			backupBytes, err := engine.GetBackupManager().ReadBackupBytes(id, pathA)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			current, err := os.ReadFile(pathA)
			if err != nil {
				return mcp.NewToolResultError(formatToolError(err)), nil
			}
			return diffResult(pathA, pathA, filepath.Base(pathA), "backup", string(backupBytes), string(current), rules, offset, byteOffset)
		}
		if pathB == "" {
			return mcp.NewToolResultError("path_b is required unless against=backup"), nil
		}
		pathB = core.NormalizePath(pathB)
		if !engine.IsPathAllowed(pathB) {
			return notAllowedResult(engine, pathB), nil
		}
		if denied := enforcePolicy(engine, core.OpRead, pathB); denied != nil {
			return denied, nil
		}
		contentA, err = os.ReadFile(pathA)
		if err != nil {
			return mcp.NewToolResultError(formatToolError(err)), nil
		}
		contentB, err = os.ReadFile(pathB)
		if err != nil {
			return mcp.NewToolResultError(formatToolError(err)), nil
		}
		return diffResult(pathA, pathB, filepath.Base(nameB), "", string(contentA), string(contentB), rules, offset, byteOffset)
	}))

	patchTool := mcp.NewTool("apply_patch",
		mcp.WithTitleAnnotation("Apply Patch"),
		mcp.WithRawOutputSchema(applyPatchOutputSchema),
		mcp.WithDescription("apply_patch — Apply a unified diff. One file: path is the destination. Several files: path is the directory root and the patch is an in-process transaction (all or nothing; not crash-durable). "+
			"dry_run previews. expected_hash for OCC on a single file. Fail-closed: no fuzzy match. Destination EOL wins (CRLF file + LF patch keeps CRLF). "+
			"If PATCH_FAILED: read_file and regenerate the hunk; do not retry the same patch. Related: diff_files, edit_file, backup."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("path", mcp.Required(), mcp.Description("Destination file (single-file patch) or directory root (multi-file patch)")),
		mcp.WithString("patch", mcp.Required(), mcp.Description("Unified diff (one or more files)")),
		mcp.WithBoolean("dry_run", mcp.Description("Preview without writing (default: false)")),
		mcp.WithString("expected_hash", mcp.Description("OCC token from last read_file")),
		mcp.WithString("detail", mcp.Description("Set to full to include a bounded diff in an OCC conflict."), mcp.Enum("full")),
		mcp.WithBoolean("include_diff", mcp.Description("Include a bounded diff in an OCC conflict.")),
		mcp.WithBoolean("allow_rewrite", mcp.Description("Bypass accidental-rewrite guard")),
		mcp.WithBoolean("create_backup", mcp.Description("Backup before write (default: true)")),
	)
	applyAuthTraceSchema(&patchTool)
	reg.addTool(patchTool, auditWrap(engine, "apply_patch", handleApplyPatch(engine)),
		`apply_patch(path:"file.go", patch:"--- a/file.go\n+++ b/file.go\n@@ -1 +1 @@\n-old\n+new\n")`,
		`apply_patch(path:"file.go", patch:"...", dry_run:true)`,
		`apply_patch(path:"proj/", patch:"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+A\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-b\n+B\n")`,
	)
}

func handleApplyPatch(engine *core.UltraFastEngine) toolHandler {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		patch, err := request.RequireString("patch")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		args, _ := request.Params.Arguments.(map[string]interface{})
		dryRun, _ := args["dry_run"].(bool)
		allowRewrite, _ := args["allow_rewrite"].(bool)
		expectedHash, _ := args["expected_hash"].(string)
		includeOCCDiff, _ := args["include_diff"].(bool)
		if detail, _ := args["detail"].(string); detail == "full" {
			includeOCCDiff = true
		}
		createBackup := true
		if v, ok := args["create_backup"].(bool); ok {
			createBackup = v
		}

		path = core.NormalizePath(path)
		if !engine.IsPathAllowed(path) {
			return notAllowedResult(engine, path), nil
		}
		if denied := enforcePolicy(engine, core.OpWrite, path); denied != nil {
			return denied, nil
		}
		if strings.Contains(patch, "*** Begin Patch") {
			return beginPatchResult(path), nil
		}
		files, err := core.ParseUnifiedDiffs(patch)
		if err != nil {
			return patchFailedResult(path, err, nil), nil
		}
		if len(files) > 1 {
			return handleMultiFilePatch(ctx, engine, path, files, dryRun, allowRewrite, createBackup, expectedHash)
		}
		parsed := &files[0]
		if !core.PatchHeaderMatches(parsed.NewFile, path) && !core.PatchHeaderMatches(parsed.OldFile, path) {
			return patchFailedResult(path, &core.PatchError{
				Reason: core.PatchReasonMalformed,
				Msg:    "patch header does not match path",
			}, map[string]string{"+++": parsed.NewFile, "---": parsed.OldFile}), nil
		}

		ctx = core.WithExpectedHash(ctx, expectedHash)
		ctx = core.WithOCCConflictDiff(ctx, includeOCCDiff)
		allowMissing := strings.Contains(core.PatchHeaderPath(parsed.OldFile), "dev/null")
		ctx, txn, txnErr := engine.BeginFileTxn(ctx, path, allowMissing)
		if txnErr != nil {
			if occ, ok := txnErr.(*core.OCCMismatchError); ok {
				return occMismatchResult("content hash != expected_hash", path, occ.Expected, occ.Actual, occ.Conflict), nil
			}
			return mcp.NewToolResultError(formatToolError(txnErr)), nil
		}
		defer txn.Release()
		snap := txn.Snapshot()
		path = snap.Path
		oldRaw := snap.Bytes
		isNew := !snap.Exists
		if allowMissing {
			isNew = true
			if !snap.Exists {
				oldRaw = nil
			}
		}

		actualHash := contentHashBytes(oldRaw)
		if expectedHash != "" && actualHash != expectedHash {
			baseline := engine.FindOCCBaseline(path, expectedHash)
			conflict := core.BuildOCCConflict(expectedHash, oldRaw, baseline)
			if includeOCCDiff {
				core.IncludeOCCConflictDiff(&conflict, oldRaw, baseline, filepath.Base(path))
			}
			return occMismatchResult("content hash != expected_hash", path, expectedHash, actualHash, conflict), nil
		}
		if expectedHash == "" && !isNew {
			if occSignal := core.CheckAutoOCC(path, actualHash); occSignal.Status != core.FeedbackOK {
				core.SetFeedback(ctx, occSignal)
				if occSignal.BlockOp {
					return hashRequiredResult(path, actualHash), nil
				}
			}
		}

		newContent, err := core.ApplyUnifiedPatch(string(oldRaw), patch)
		if err != nil {
			return patchFailedResult(path, err, nil), nil
		}

		if !isNew {
			if sig := core.CheckEditRewrite(string(oldRaw), newContent, int64(len(oldRaw))); sig.BlockOp && !allowRewrite {
				return rewriteBlockedResult(path, sig.Message, len(oldRaw), len(newContent)), nil
			}
		}

		added, removed, _ := core.DiffCounts(string(oldRaw), newContent)
		preview := core.RenderDiff(string(oldRaw), newContent, filepath.Base(path), "stat")
		if dryRun {
			shown := responsePath(path)
			msg := fmt.Sprintf("DRY_RUN %s | %s | +%d -%d", shown, preview, added, removed)
			if note := diskPathNote(path); note != "" {
				msg += "\n" + note
			}
			sc := markSimulated(map[string]any{
				"path": shown, "lines_added": added, "lines_removed": removed, "message": msg,
			}, actualHash, contentHashBytes([]byte(newContent)))
			return mcp.NewToolResultStructured(sc, msg), nil
		}

		var backupID string
		if !createBackup {
			txn.SkipBackup()
		}
		backupID, err = txn.Commit(ctx, []byte(newContent), false, "apply_patch", "")
		if err != nil {
			return mcp.NewToolResultError(formatToolError(err)), nil
		}
		_, _, hash, verified := verifyOnDiskWrite(engine, path)
		if verified {
			core.RecordWriteHash(path, hash)
		}
		shown := responsePath(path)
		msg := fmt.Sprintf("PATCHED %s | +%d -%d", shown, added, removed)
		if backupID != "" {
			msg += " | UNDO:" + backupID
		}
		if note := diskPathNote(path); note != "" {
			msg += "\n" + note
		}
		sc := markApplied(map[string]any{
			"path": shown, "lines_added": added, "lines_removed": removed, "message": msg,
		})
		if hash != "" {
			sc["content_hash"] = hash
		}
		if backupID != "" {
			sc["backup_id"] = backupID
		}
		return mcp.NewToolResultStructured(sc, msg), nil
	}
}

func rollbackIncompleteResult(base string, err error) *mcp.CallToolResult {
	var rolled *core.RollbackError
	if !errors.As(err, &rolled) {
		return nil
	}
	code := errCodeRollbackFailed
	suggestion := "inspect the listed paths; do not assume the patch was fully reverted"
	switch rolled.Status {
	case "partial":
		code = errCodeRollbackPartial
	case "complete":
		code = errCodeRollbackComplete
		suggestion = "the patch was reverted; re-read and regenerate, do not retry the same patch"
	}
	return pathErrorResultDetails(code, rolled.Error(), base, map[string]any{
		"rollback_status": rolled.Status,
		"rollback_errors": rolled.Failures,
	}, suggestion)
}

func handleMultiFilePatch(ctx context.Context, engine *core.UltraFastEngine, base string, files []core.ParsedPatch, dryRun, allowRewrite, createBackup bool, expectedHash string) (*mcp.CallToolResult, error) {
	if expectedHash != "" {
		return validationResult("expected_hash is only valid for a single-file patch", "expected_hash", "omitted for multi-file"), nil
	}
	for _, f := range files {
		target := f.NewFile
		if target == "" || target == "/dev/null" {
			target = f.OldFile
		}
		target = strings.TrimPrefix(target, "b/")
		target = strings.TrimPrefix(target, "a/")
		if target == "" || target == "/dev/null" {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(base, target)
		}
		if denied := enforcePolicy(engine, core.OpWrite, target); denied != nil {
			return denied, nil
		}
	}
	res, err := engine.ApplyMultiFilePatch(ctx, files, core.MultiFilePatchOpts{
		BaseDir:      base,
		DryRun:       dryRun,
		AllowRewrite: allowRewrite,
		CreateBackup: createBackup,
	})
	if err != nil {
		if res := rollbackIncompleteResult(base, err); res != nil {
			return res, nil
		}
		var occ *core.OCCMismatchError
		if errors.As(err, &occ) {
			return occMismatchResult("content hash != expected_hash", base, occ.Expected, occ.Actual, occ.Conflict), nil
		}
		var blocked *core.RewriteBlockedError
		if errors.As(err, &blocked) {
			return rewriteBlockedResult(blocked.Path, blocked.Message, blocked.OldLen, blocked.NewLen), nil
		}
		var pe *core.PathError
		if errors.As(err, &pe) && pe != nil && strings.Contains(strings.ToLower(pe.Error()), "access denied") {
			return notAllowedResult(engine, pe.Path), nil
		}
		var patchErr *core.PatchError
		if errors.As(err, &patchErr) {
			return patchFailedResult(base, err, nil), nil
		}
		return mcp.NewToolResultError(formatToolError(err)), nil
	}

	filesOut := make([]map[string]any, 0, len(res.Files))
	added, removed := 0, 0
	var b strings.Builder
	if dryRun {
		b.WriteString("DRY_RUN")
	} else {
		b.WriteString("PATCHED")
	}
	fmt.Fprintf(&b, " %d files", len(res.Files))
	for _, f := range res.Files {
		added += f.Added
		removed += f.Removed
		entry := map[string]any{
			"path": f.Path, "lines_added": f.Added, "lines_removed": f.Removed,
		}
		if f.NewHash != "" {
			entry["content_hash"] = f.NewHash
		}
		if f.BackupID != "" {
			entry["backup_id"] = f.BackupID
		}
		if dryRun {
			entry["current_hash"] = f.OldHash
			entry["predicted_hash"] = f.NewHash
		} else if f.NewHash != "" {
			core.RecordWriteHash(f.Path, f.NewHash)
		}
		filesOut = append(filesOut, entry)
		fmt.Fprintf(&b, " | %s +%d -%d", filepath.Base(f.Path), f.Added, f.Removed)
	}
	msg := b.String()
	payload := map[string]any{
		"path": base, "files": filesOut, "lines_added": added, "lines_removed": removed, "message": msg,
	}
	if dryRun {
		return mcp.NewToolResultStructured(markSimulated(payload, "", ""), msg), nil
	}
	return mcp.NewToolResultStructured(markApplied(payload), msg), nil
}
