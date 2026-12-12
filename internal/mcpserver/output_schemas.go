package mcpserver

import "encoding/json"

// Output schemas (MCP outputSchema) for the core tools. Published once per
// session via tools/list; the descriptions here are the interop contract that
// replaces CLAUDE.md for third-party MCP clients.
//
// KEEP IN SYNC with editStructured / multiEditStructured / writeStructured /
// readStructured / searchStructured / listStructured / batchStructured /
// backupStructured / attachAuthTrace. Guarded by output_schema_test.go and
// output_schema_sweep_test.go.

var readFileOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {"type": "string", "description": "Raw file body, never line-number prefixes (possibly truncated; truncation is annotated inline and via truncated). The text block numbers lines; strip that prefix before edit_file."},
    "content_hash": {"type": "string", "description": "FNV-1a 8-hex hash of the FULL file bytes from the same snapshot as content. Pass as expected_hash on a subsequent edit. On batch reads this field is omitted at the top level; each files[] entry has its own content_hash."},
    "path": {"type": "string", "description": "Canonical path actually read (single-file reads)"},
    "status": {"type": "string", "description": "ok | partial | truncated | failed"},
    "truncated": {"type": "boolean", "description": "True only when a server limit cut the requested body (auto-cap, omitted head/tail cap, or line-width). A completed explicit range, head, tail, or max_lines selection is false even if the file is longer."},
    "start_line": {"type": "integer", "description": "First line of a range/head/tail read (1-based, actual)"},
    "end_line": {"type": "integer", "description": "Last line returned (1-based, inclusive, clamped to file length)"},
    "total_lines": {"type": "integer", "description": "Total lines in the full file"},
    "files": {"type": "array", "description": "Per-file results for batch reads (paths). Item errors are listed here; status=partial when mixed.", "items": {"type": "object"}},
    "continuation": {"type": "object", "description": "Present only when truncated. Single-file and files[].continuation: start_line/max_lines advance to the next chunk; reread contains read_file range arguments to recover width-cut lines; earlier contains range arguments for lines omitted by a capped tail. Add the entry path to those arguments. Batch top-level: kind=batch, file_indexes lists zero-based positions in files[] with continuation, including detail=summary. Completed explicit selections have no continuation."},
    "presentation": {"type": "string", "description": "structured when --response-mode=structured. Batch bodies then live only in files[].content; top-level content and the text fallback are a summary. Absent in compat mode."}
  },
  "required": ["content"]
}`)

var writeFileOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Absolute canonical host path observed after the write"},
    "bytes_written": {"type": "integer", "description": "Actual byte length observed by reopening the final host file after hooks and EOL preservation"},
    "verified": {"type": "boolean", "description": "True only when the final host file was independently reopened and measured after the atomic write"},
    "content_hash": {"type": "string", "description": "FNV-1a 8-hex hash computed from the reopened host file. Pass as expected_hash on a subsequent edit_file/multi_edit to chain operations without re-reading."},
    "backup_id": {"type": "string", "description": "Present when a safety backup was auto-created (adaptive guard). Full ID for backup(action:'restore') or backup(action:'undo_last')."},
    "feedback": {"type": "string", "description": "Non-blocking warning (truncation/inflation/rewrite heuristics or failed post-write read-back)"},
    "status": {"type": "string", "description": "applied (write_file has no dry_run)"},
    "message": {"type": "string", "description": "Human-readable summary, identical to the text content block"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}, "auth_notice": {"type": "string"}
  },
  "required": ["path", "bytes_written", "verified", "message"]
}`)

var setTraceOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string"},
    "message": {"type": "string"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}
  },
  "required": ["status", "message"]
}`)

var editFileOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string"},
    "replacements": {"type": "integer", "description": "Number of replacements applied"},
    "lines_added": {"type": "integer"},
    "lines_removed": {"type": "integer"},
    "total_lines": {"type": "integer", "description": "Total lines in the file after the edit"},
    "content_hash": {"type": "string", "description": "Post-edit FNV-1a 8-hex hash. Pass as expected_hash on the NEXT edit to chain edits without re-reading."},
    "backup_id": {"type": "string", "description": "Full backup ID for backup(action:'restore') / undo"},
    "parent_backup_id": {"type": "string", "description": "Previous backup in the undo chain (step-through undo)"},
    "risk_warning": {"type": "string"},
    "structure_warning": {"type": "string", "description": "Delimiter/balance warning introduced by this edit"},
    "integrity": {"type": "string", "description": "Post-edit integrity verification result (HIGH/CRITICAL ops)"},
    "external_change": {"type": "string", "description": "Auto-OCC notice: file changed on disk since last session read/write"},
    "match_method": {"type": "string", "description": "How old_text was matched: exact, tolerant_whitespace, fallback, regex, occurrence, search_replace, range, insert"},
    "status": {"type": "string", "description": "applied or simulated (dry_run)"},
    "current_hash": {"type": "string", "description": "Hash of the file before a dry_run (same as on-disk)"},
    "predicted_hash": {"type": "string", "description": "Hash the file would have after applying the dry_run"},
    "message": {"type": "string", "description": "Human-readable summary incl. diff, identical to the text content block"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}, "auth_notice": {"type": "string"}
  },
  "required": ["path", "replacements", "lines_added", "lines_removed", "total_lines", "message"]
}`)

var multiEditOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string"},
    "successful_edits": {"type": "integer"},
    "total_edits": {"type": "integer"},
    "lines_added": {"type": "integer"},
    "lines_removed": {"type": "integer"},
    "total_lines": {"type": "integer"},
    "content_hash": {"type": "string", "description": "Post-edit FNV-1a 8-hex hash (OCC token for the next edit)"},
    "backup_id": {"type": "string"},
    "parent_backup_id": {"type": "string"},
    "risk_warning": {"type": "string"},
    "structure_warning": {"type": "string"},
    "integrity": {"type": "string"},
    "status": {"type": "string", "description": "applied or simulated (dry_run)"},
    "current_hash": {"type": "string", "description": "Hash of the file before a dry_run"},
    "predicted_hash": {"type": "string", "description": "Hash the file would have after applying the dry_run"},
    "message": {"type": "string"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}, "auth_notice": {"type": "string"}
  },
  "required": ["path", "successful_edits", "total_edits", "message"]
}`)

var searchFilesOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty | truncated"},
    "match_count": {"type": "integer", "description": "Exact total when the walk finished; otherwise the count known so far (not a guessed total). May exceed len(matches) when this page was capped after a complete scan."},
    "truncated": {"type": "boolean", "description": "True when more matches exist beyond this page or a byte budget cut the response"},
    "hidden_count": {"type": "integer", "description": "Entries skipped during the walk (total); the reasons are in hidden_breakdown. Not 0 with no_ignore:true: secret paths and build dirs are skipped in every mode."},
    "hidden_breakdown": {"type": "object", "description": "Skipped entries by reason: ignored (ignore rules — the only bucket no_ignore:true turns off), secret (secret paths), build_dir (build/cache dirs). Omitted when all three are 0, including when the ripgrep backend ran the search.", "properties": {"ignored": {"type": "integer"}, "secret": {"type": "integer"}, "build_dir": {"type": "integer"}}},
    "matches": {"type": "array", "description": "Content hits grouped by path: {path, hits: [{line, text}]}. Context requests put context and context_line_numbers on each hit, not a repeated path. Filename and summary rows stay flat {path}. Empty on count_only.", "items": {"type": "object"}},
    "scope": {"type": "object", "description": "Path/pattern/filters actually used"},
    "continuation": {"type": "object", "description": "When truncated: next page of the same path/pattern. next_offset and max_results are integers. hint is the readable instruction. Never means retry the same mutation.", "properties": {"next_offset": {"type": "integer"}, "max_results": {"type": "integer"}, "hint": {"type": "string"}}},
    "message": {"type": "string", "description": "Brief summary of match_count and scope. Not a copy of matches or of the text content block."},
    "presentation": {"type": "string", "description": "structured when the server runs with --response-mode=structured: the hits stay once, in matches, and the text block is a brief summary"}
  },
  "required": ["status", "match_count", "truncated", "hidden_count", "message"]
}`)

var listDirectoryOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string"},
    "status": {"type": "string", "description": "ok | empty | truncated"},
    "truncated": {"type": "boolean"},
    "hidden_count": {"type": "integer", "description": "Entries skipped by the tree walk: ignore-rule matches (.gitignore/.cursorignore/.fsultraignore), secret paths, build/cache directories and explicit exclude patterns. Explicit on directory_tree."},
    "format": {"type": "string", "description": "compact | json | tree | sizes | lines"},
    "entries": {"type": "array", "description": "Directory entries {name, type, size, modified} when available; output_format=lines returns census rows {path, lines} (newline counts)", "items": {"type": "object"}},
    "entry_count": {"type": "integer"},
    "continuation": {"type": "object", "description": "When truncated: offset is the next sorted index. hint says how to continue. Do not raise max_nodes to recover a cut page."},
    "message": {"type": "string", "description": "Human-readable listing, identical to the text content block"},
    "presentation": {"type": "string", "description": "structured when the server runs with --response-mode=structured: the listing stays once, in entries, and the text block is a brief summary"}
  },
  "required": ["path", "status", "truncated", "message"]
}`)

var batchOperationsOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | partial | failed | simulated"},
    "kind": {"type": "string", "description": "request | pipeline | rename"},
    "success": {"type": "boolean"},
    "total": {"type": "integer"},
    "completed": {"type": "integer"},
    "failed": {"type": "integer"},
    "items": {"type": "array", "description": "Per-item result {index, type, path, success, error, skipped, dest}", "items": {"type": "object"}},
    "backup_id": {"type": "string"},
    "rollback_status": {"type": "string", "description": "complete | partial | failed"},
    "retryable": {"type": "boolean", "description": "False when any write may already have been applied — do not replay blindly"},
    "message": {"type": "string"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}, "auth_notice": {"type": "string"}
  },
  "required": ["status", "success", "message"]
}`)

var listAllowedDirectoriesOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty (insecure-open with no roots listed)"},
    "paths": {"type": "array", "description": "Sandbox roots this server may read and write", "items": {"type": "string"}},
    "source": {"type": "string", "description": "How roots were chosen (flags, roots, insecure, ...)"},
    "insecure_open": {"type": "boolean", "description": "True when the sandbox is disabled"},
    "profile": {"type": "string", "description": "Tool catalog: strict | ultra"},
    "roots_mode": {"type": "string", "description": "How MCP client Roots combine with CLI paths: replace | union | ignore"},
    "readonly": {"type": "boolean", "description": "True when --readonly is set"},
    "response_mode": {"type": "string", "description": "compat or structured. structured keeps file bodies once in structuredContent."},
    "tool_count": {"type": "integer", "description": "Number of tools registered on this server"},
    "version": {"type": "string", "description": "Server version. initialize already sends it; this is the copy the model sees."},
    "commit": {"type": "string", "description": "Build commit, or dev when go build did not stamp -ldflags."},
    "build_date": {"type": "string", "description": "Build date stamped at link time, or unknown."},
    "message": {"type": "string", "description": "Brief summary. Roots are in paths; the text content block lists them for text-only clients."}
  },
  "required": ["status", "paths", "version", "commit", "build_date", "message"]
}`)

var diffFilesOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | identical | equivalent | truncated"},
    "path_a": {"type": "string"},
    "path_b": {"type": "string"},
    "identical": {"type": "boolean"},
    "added": {"type": "integer"},
    "removed": {"type": "integer"},
    "against": {"type": "string", "description": "Present when comparing against a backup"},
    "equivalent": {"type": "boolean", "description": "True only when normalize rules made the sides equal. identical stays false unless the original bytes match."},
    "comparison_basis": {"type": "string", "description": "literal or normalized"},
    "rules_applied": {"type": "integer"},
    "matches_a": {"type": "integer", "description": "Normalize matches on the left side"},
    "matches_b": {"type": "integer", "description": "Normalize matches on the right side"},
    "normalized_diff": {"type": "boolean", "description": "True when message is a diff of rewritten text, not a patch for the original files"},
    "truncated": {"type": "boolean", "description": "True when the diff was cut to stay inside the response budget"},
    "continuation": {"type": "object", "description": "When truncated: offset is the next diff line (1-based). Pass it back as diff_files offset. byte_offset resumes inside a cut line."},
    "message": {"type": "string", "description": "Unified diff, identical notice, or normalized comparison. Identical to the text content block"}
  },
  "required": ["status", "message"]
}`)

var applyPatchOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "applied or simulated (dry_run)"},
    "path": {"type": "string"},
    "files": {"type": "array", "description": "Per-file results for a multi-file patch", "items": {"type": "object"}},
    "lines_added": {"type": "integer"},
    "lines_removed": {"type": "integer"},
    "content_hash": {"type": "string", "description": "Post-write OCC hash when applied and verified"},
    "backup_id": {"type": "string"},
    "current_hash": {"type": "string", "description": "On-disk hash before a dry_run"},
    "predicted_hash": {"type": "string", "description": "Hash the file would have after applying the dry_run"},
    "message": {"type": "string", "description": "Human-readable summary, identical to the text content block"},
    "mandate_id": {"type": "string"}, "policy_version": {"type": "string"}, "strength": {"type": "string"}, "ticket_id": {"type": "string"}, "scope_note": {"type": "string"}, "auth_notice": {"type": "string"}
  },
  "required": ["status", "path", "message"]
}`)

var backupOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty"},
    "action": {"type": "string"},
    "items": {"type": "array", "description": "Backup/trash entries for list-like actions", "items": {"type": "object"}},
    "backup_id": {"type": "string"},
    "message": {"type": "string"}
  },
  "required": ["status", "action", "message"]
}`)

var securityPolicyOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "enabled": {"type": "boolean", "description": "True when a file security policy is loaded"},
    "levels": {"type": "array", "items": {"type": "string"}, "description": "Level names only. Patterns and paths are not listed."},
    "precedence": {"type": "string"},
    "agent_can_modify": {"type": "boolean", "description": "Always false. Restart the server to change the policy."}
  },
  "required": ["enabled", "levels", "precedence", "agent_can_modify"]
}`)

var githubIssuesOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty | truncated | applied | failed"},
    "action": {"type": "string", "description": "Requested action. failed results use unknown when the action was not recorded."},
    "repo": {"type": "string"},
    "hostname": {"type": "string"},
    "state": {"type": "string"},
    "issues": {"type": "array", "items": {"type": "object"}},
    "count": {"type": "integer"},
    "truncated": {"type": "boolean"},
    "pull_requests_omitted": {"type": "integer"},
    "untrusted_content": {"type": "boolean"},
    "continuation": {"type": "object"},
    "number": {"type": "integer"},
    "title": {"type": "string"},
    "body": {"type": "string"},
    "body_truncated": {"type": "boolean"},
    "labels": {"type": "array"},
    "assignees": {"type": "array"},
    "updated_at": {"type": "string"},
    "url": {"type": "string"},
    "comments": {"type": "array", "items": {"type": "object"}},
    "message": {"type": "string"},
    "comment_url": {"type": "string"},
    "error": {"type": "object", "description": "Tool execution error. Present only when status is failed. code, message, suggestion, retryable, recovery, details."}
  },
  "required": ["status", "action"]
}`)

var gitlabIssuesOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty | truncated | applied | failed"},
    "action": {"type": "string", "description": "Requested action. failed results use unknown when the action was not recorded."},
    "repo": {"type": "string"},
    "base_url": {"type": "string"},
    "state": {"type": "string"},
    "issues": {"type": "array", "items": {"type": "object"}},
    "count": {"type": "integer"},
    "truncated": {"type": "boolean"},
    "untrusted_content": {"type": "boolean"},
    "continuation": {"type": "object"},
    "number": {"type": "integer"},
    "title": {"type": "string"},
    "body": {"type": "string"},
    "body_truncated": {"type": "boolean"},
    "labels": {"type": "array"},
    "updated_at": {"type": "string"},
    "url": {"type": "string"},
    "comments": {"type": "array", "items": {"type": "object"}},
    "message": {"type": "string"},
    "note_id": {"type": "integer"},
    "error": {"type": "object", "description": "Tool execution error. Present only when status is failed. code, message, suggestion, retryable, recovery, details."}
  },
  "required": ["status", "action"]
}`)

var analyzeCodeOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | empty | unavailable | error | partial"},
    "action": {"type": "string", "description": "symbols | lint | sec | impact"},
    "findings": {"type": "array", "items": {"type": "object"}, "description": "Hits {path,line,col,symbol,kind,message,severity,suggestion,start_line,end_line,container,signature,range_kind,range_status,content_hash,parser}. range_status exact is safe for replace_range; unavailable is not."},
    "content_hash": {"type": "string", "description": "FNV-1a of the single file analyzed. Omitted for a directory of several files; each finding then carries its own content_hash."},
    "truncated": {"type": "boolean"},
    "tool": {"type": "string", "description": "go-ast | go-vet | staticcheck | govulncheck | search | regex | cs-lexer | text"},
    "retryable": {"type": "boolean"},
    "message": {"type": "string", "description": "Text fallback, identical to the text content block"}
  },
  "required": ["status", "action", "findings", "truncated", "tool", "retryable", "message"]
}`)

var getFileInfoOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "ok | partial"},
    "path": {"type": "string"},
    "name": {"type": "string"},
    "type": {"type": "string", "description": "file | dir"},
    "size": {"type": "integer", "description": "Omitted when the path is protected or hidden"},
    "mode": {"type": "string"},
    "modified": {"type": "string"},
    "mime": {"type": "string"},
    "files": {"type": "array", "items": {"type": "object"}, "description": "Batch results. Each item has path and status ok|error."},
    "message": {"type": "string", "description": "Text fallback, identical to the text content block"}
  },
  "required": ["status", "message"]
}`)

var fileMutationOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "description": "applied | partial"},
    "path": {"type": "string"},
    "source_path": {"type": "string"},
    "dest_path": {"type": "string"},
    "permanent": {"type": "boolean"},
    "sd_id": {"type": "string"},
    "files": {"type": "array", "items": {"type": "object"}},
    "message": {"type": "string", "description": "Text fallback, identical to the text content block"}
  },
  "required": ["status", "message"]
}`)

var projectMapOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "roots": {"type": "array", "description": "Effective allowed roots of this server", "items": {"type": "string"}},
    "truncated": {"type": "boolean", "description": "True when a limit (entries, time, metadata bytes) cut the walk"},
    "limits": {"type": "object", "description": "Limits that were in force: max_entries, max_depth, max_time_ms, max_bytes_metadata, elapsed_ms, visited_entries"},
    "summary_scope": {"type": "string", "description": "Scope of every counter: visited_entries. Totals describe what the walk reached, not the whole repository."},
    "summary": {"type": "object", "description": "visited_files, visited_dirs, by_extension, largest_files, key_files. Hidden paths are never counted."},
    "structure": {"type": "array", "description": "Pre-order skeleton {path, type, children, notable}. Directories carry a trailing slash. detail=summary: the top level only. detail=normal: directories only (the cheap orientation). detail=full: directories and files.", "items": {"type": "object"}},
    "policy": {"type": "object", "description": "Public policy facts only (profile, roots_mode, auto_occ, readonly, notes). Never policy patterns or protected paths. Absent when include_policy is false."},
    "warnings": {"type": "array", "description": "Non-fatal notes: truncation cause, unreadable directories, clamped depth", "items": {"type": "string"}},
    "message": {"type": "string", "description": "Brief summary, identical to the text content block"},
    "presentation": {"type": "string", "description": "structured when the server runs with --response-mode=structured: the skeleton stays once, in structure/.summary, and the text block is a brief summary"}
  },
  "required": ["roots", "truncated", "limits", "summary_scope", "summary", "structure", "warnings", "message"]
}`)
