package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mcp/filesystem-ultra/core"
)

// registerAliases registers the 6 compatibility aliases
func registerAliases(reg *toolRegistry) {
	s := reg.server

	s.AddTool(mcp.NewTool("read_text_file",
		mcp.WithTitleAnnotation("Read File (alias)"),
		mcp.WithDescription("Alias for read_file. To modify/edit files use edit_file tool. Related: edit_file, write_file, search_files, multi_edit."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to file (WSL or Windows format)")),
		mcp.WithNumber("max_lines", mcp.Description("Max lines (optional, 0=all)")),
		mcp.WithString("mode", mcp.Description("Mode: all, head, tail")),
		mcp.WithNumber("start_line", mcp.Description("Starting line number (1-indexed)")),
		mcp.WithNumber("end_line", mcp.Description("Ending line number (inclusive)")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" to read file as base64-encoded binary")),
	), reg.readFileHandler)

	s.AddTool(mcp.NewTool("search",
		mcp.WithTitleAnnotation("Search (alias)"),
		mcp.WithDescription("Alias for search_files. To edit found files use edit_file tool. Related: edit_file, read_file, multi_edit, batch_operations."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Base directory or file (WSL or Windows format)")),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Regex or literal pattern")),
		mcp.WithBoolean("include_content", mcp.Description("Search file contents. Omitted: content, unless the pattern is a filename glob and not a regex. Explicit false: names only.")),
		mcp.WithString("file_types", mcp.Description("Comma-separated file extensions (e.g., '.go,.txt')")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive search (default: false)")),
		mcp.WithBoolean("whole_word", mcp.Description("Match whole words only (default: false)")),
		mcp.WithBoolean("include_context", mcp.Description("Include context lines (default: false)")),
		mcp.WithNumber("context_lines", mcp.Description("Number of context lines (default: 3)")),
		mcp.WithBoolean("count_only", mcp.Description("Count pattern occurrences without full search (default: false)")),
		mcp.WithString("return_lines", mcp.Description("Return line numbers of count matches (true/false, for count_only mode)")),
	), reg.searchFilesHandler)

	s.AddTool(mcp.NewTool("edit",
		mcp.WithTitleAnnotation("Edit File (alias)"),
		mcp.WithDescription("Alias for edit_file — prefer using edit_file directly. Edit, modify, replace text in files with auto-backup."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to file (WSL or Windows format)")),
		mcp.WithString("old_text", mcp.Description("Text to be replaced (default mode)")),
		mcp.WithString("new_text", mcp.Description("New text to replace with (default mode)")),
		mcp.WithString("old_str", mcp.Description("Alias for old_text")),
		mcp.WithString("new_str", mcp.Description("Alias for new_text")),
		mcp.WithBoolean("force", mcp.Description("Force operation even if CRITICAL risk (default: false)")),
		mcp.WithString("mode", mcp.Description("Edit mode: \"replace\" (default), \"search_replace\", \"regex\"")),
		mcp.WithNumber("occurrence", mcp.Description("Which occurrence to replace: 1=first, 2=second, -1=last, -2=second-to-last. Omitted: old_text must match once")),
		mcp.WithString("pattern", mcp.Description("Regex or literal pattern (for search_replace and regex modes)")),
		mcp.WithString("replacement", mcp.Description("Replacement text (for search_replace mode)")),
		mcp.WithString("patterns_json", mcp.Description("JSON array of patterns for regex mode: [{\"pattern\": \"regex\", \"replacement\": \"$1...\", \"limit\": -1}]")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive matching (default: true, for regex mode)")),
		mcp.WithBoolean("create_backup", mcp.Description("Create backup before transformation (default: true, for regex mode)")),
		mcp.WithBoolean("dry_run", mcp.Description("Validate without applying changes (default: false, for regex mode)")),
		mcp.WithBoolean("whole_word", mcp.Description("Match whole words only (default: false, for occurrence mode)")),
	), reg.editFileHandler)

	s.AddTool(mcp.NewTool("write",
		mcp.WithTitleAnnotation("Write File (alias)"),
		mcp.WithDescription("Alias for write_file — create new files or overwrite. For modifying existing files use edit_file instead."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path where to write")),
		mcp.WithString("content", mcp.Description("Text content to write")),
		mcp.WithString("content_base64", mcp.Description("Base64-encoded binary content")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" for base64 content")),
	), reg.writeFileHandler)

	s.AddTool(mcp.NewTool("create_file",
		mcp.WithTitleAnnotation("Create File (alias)"),
		mcp.WithDescription("Alias for write_file — create new files. For modifying/editing existing files use edit_file instead."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path for the new file")),
		mcp.WithString("content", mcp.Description("Text content to write")),
		mcp.WithString("content_base64", mcp.Description("Base64-encoded binary content")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" for base64 content")),
	), reg.writeFileHandler)

	s.AddTool(mcp.NewTool("directory_tree",
		mcp.WithTitleAnnotation("Directory Tree (alias)"),
		mcp.WithDescription("Alias for list_directory. Related: search_files, read_file, edit_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to directory")),
	), reg.listDirHandler)
}

// registerClaudeCodeAliases registers 7 aliases matching Claude Code tool names:
// View, Edit, Write, Replace, LS, GlobTool, GrepTool
func registerClaudeCodeAliases(reg *toolRegistry) {
	s := reg.server

	s.AddTool(mcp.NewTool("View",
		mcp.WithTitleAnnotation("View File (Claude Code style)"),
		mcp.WithDescription("Read file from local filesystem. By default reads up to 2000 lines from the start. "+
			"Alias for read_file. Related: edit_file, write_file, search_files."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to file (WSL or Windows format)")),
		mcp.WithNumber("max_lines", mcp.Description("Max lines (optional, 0=all)")),
		mcp.WithString("mode", mcp.Description("Mode: all, head, tail")),
		mcp.WithNumber("start_line", mcp.Description("Starting line number (1-indexed)")),
		mcp.WithNumber("end_line", mcp.Description("Ending line number (inclusive)")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" to read file as base64-encoded binary")),
	), reg.readFileHandler)

	s.AddTool(mcp.NewTool("Edit",
		mcp.WithTitleAnnotation("Edit File (Claude Code style)"),
		mcp.WithDescription("Edit files. For large edits use Write to overwrite entire file. "+
			"Alias for edit_file with auto-backup. Related: read_file, write_file, multi_edit."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to file (WSL or Windows format)")),
		mcp.WithString("old_text", mcp.Description("Text to be replaced")),
		mcp.WithString("new_text", mcp.Description("New text to replace with")),
		mcp.WithString("old_str", mcp.Description("Alias for old_text")),
		mcp.WithString("new_str", mcp.Description("Alias for new_text")),
		mcp.WithBoolean("force", mcp.Description("Force operation even if CRITICAL risk (default: false)")),
		mcp.WithString("mode", mcp.Description("Edit mode: \"replace\" (default), \"search_replace\", \"regex\"")),
		mcp.WithNumber("occurrence", mcp.Description("Which occurrence to replace: 1=first, -1=last")),
		mcp.WithString("pattern", mcp.Description("Regex or literal pattern (for search_replace and regex modes)")),
		mcp.WithString("replacement", mcp.Description("Replacement text (for search_replace mode)")),
		mcp.WithString("patterns_json", mcp.Description("JSON array of patterns for regex mode")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive matching (default: true)")),
		mcp.WithBoolean("create_backup", mcp.Description("Create backup before edit (default: true)")),
		mcp.WithBoolean("dry_run", mcp.Description("Validate without applying changes (default: false)")),
		mcp.WithBoolean("whole_word", mcp.Description("Match whole words only")),
	), reg.editFileHandler)

	s.AddTool(mcp.NewTool("Write",
		mcp.WithTitleAnnotation("Write File (Claude Code style)"),
		mcp.WithDescription("Write/overwrite entire file. Before using: read with View, verify directory with LS. "+
			"Alias for write_file. Related: read_file, edit_file."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path where to write")),
		mcp.WithString("content", mcp.Description("Text content to write")),
		mcp.WithString("content_base64", mcp.Description("Base64-encoded binary content")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" for base64 content")),
	), reg.writeFileHandler)

	s.AddTool(mcp.NewTool("Replace",
		mcp.WithTitleAnnotation("Replace File (Claude Code style)"),
		mcp.WithDescription("Same as Write — overwrites the entire file. "+
			"Alias for write_file. Related: read_file, edit_file."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path where to write")),
		mcp.WithString("content", mcp.Description("Text content to write")),
		mcp.WithString("content_base64", mcp.Description("Base64-encoded binary content")),
		mcp.WithString("encoding", mcp.Description("Set to \"base64\" for base64 content")),
	), reg.writeFileHandler)

	s.AddTool(mcp.NewTool("LS",
		mcp.WithTitleAnnotation("List Directory (Claude Code style)"),
		mcp.WithDescription("List files and directories. Path must be absolute. "+
			"Alias for list_directory. Related: search_files, read_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to directory")),
	), reg.listDirHandler)

	s.AddTool(mcp.NewTool("GlobTool",
		mcp.WithTitleAnnotation("Glob Pattern (Claude Code style)"),
		mcp.WithDescription("Fast pattern matching over any codebase. Supports patterns like *.go, **/*.ts. "+
			"Returns paths ordered by modification time. Alias for search_files (filename-only mode). "+
			"Related: GrepTool, read_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Base directory (WSL or Windows format)")),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Glob pattern (e.g., *.go, **/*.ts)")),
		mcp.WithString("file_types", mcp.Description("Comma-separated extensions filter (e.g., '.go,.txt')")),
	), reg.searchFilesHandler)

	s.AddTool(mcp.NewTool("GrepTool",
		mcp.WithTitleAnnotation("Grep Search (Claude Code style)"),
		mcp.WithDescription("Fast content search by regex. Built on ripgrep when available. "+
			"Filter files with include parameter. Alias for search_files with content search. "+
			"Related: GlobTool, read_file, edit_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Base directory or file (WSL or Windows format)")),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Regex pattern")),
		mcp.WithString("include", mcp.Description("Glob pattern to filter files (e.g., *.go, **/*.ts)")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive (default: false)")),
		mcp.WithBoolean("include_context", mcp.Description("Include context lines (default: false)")),
		mcp.WithNumber("context_lines", mcp.Description("Number of context lines (default: 3)")),
		mcp.WithString("output", mcp.Description("Output mode: content, files_with_matches, count")),
	), reg.searchFilesHandler)
}

// registerSuperTool registers the fs super-tool that dispatches to all 16 tools
func registerSuperTool(reg *toolRegistry) {
	s := reg.server
	engine := reg.engine
	toolHandlers := reg.handlers

	fsTool := mcp.NewTool("fs",
		mcp.WithTitleAnnotation("Filesystem Super-Tool"),
		mcp.WithDescription("[Super-tool] Single entry point for ALL filesystem operations: "+
			"read, write, edit, multi-edit, search, list directory, move, copy, delete, "+
			"rename files, create directory, batch operations, backup/undo/restore, "+
			"analyze, WSL sync, server info. Use when individual tools are not available. "+
			"Set action param to select operation: read_file, write_file, edit_file, "+
			"multi_edit, list_directory, search_files, analyze_operation, create_directory, "+
			"delete_file, move_file, copy_file, get_file_info, batch_operations, backup, "+
			"wsl, server_info. Pass all operation params alongside action. "+
			"Example: fs(action:\"edit_file\", path:\"f.go\", old_text:\"x\", new_text:\"y\")"),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		// Routing
		mcp.WithString("action", mcp.Required(), mcp.Description(
			"Operation to perform: read_file, write_file, edit_file, multi_edit, "+
				"list_directory, search_files, analyze_operation, create_directory, "+
				"delete_file, move_file, copy_file, get_file_info, batch_operations, "+
				"backup, wsl, server_info")),
		// Universal
		mcp.WithString("path", mcp.Description("File or directory path")),
		// read_file
		mcp.WithNumber("start_line", mcp.Description("Start line (1-indexed)")),
		mcp.WithNumber("end_line", mcp.Description("End line (inclusive)")),
		mcp.WithNumber("max_lines", mcp.Description("Max lines (0=all)")),
		mcp.WithString("mode", mcp.Description("Read: all/head/tail — Edit: replace/search_replace/regex")),
		mcp.WithString("encoding", mcp.Description("\"base64\" for binary read/write")),
		// write_file
		mcp.WithString("content", mcp.Description("Text content")),
		mcp.WithString("content_base64", mcp.Description("Base64 binary content")),
		// edit_file
		mcp.WithString("old_text", mcp.Description("Text to replace")),
		mcp.WithString("new_text", mcp.Description("Replacement text")),
		mcp.WithString("old_str", mcp.Description("Alias for old_text")),
		mcp.WithString("new_str", mcp.Description("Alias for new_text")),
		mcp.WithNumber("occurrence", mcp.Description("Occurrence: 1=first, -1=last")),
		mcp.WithBoolean("force", mcp.Description("Force past CRITICAL risk")),
		mcp.WithBoolean("whole_word", mcp.Description("Whole word matching")),
		// search_files
		mcp.WithString("pattern", mcp.Description("Search/regex pattern")),
		mcp.WithString("replacement", mcp.Description("Replacement (search_replace)")),
		mcp.WithString("patterns_json", mcp.Description("Regex patterns JSON array")),
		mcp.WithBoolean("include_content", mcp.Description("Search file contents")),
		mcp.WithString("file_types", mcp.Description("Extension filter (.go,.txt)")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive")),
		mcp.WithBoolean("include_context", mcp.Description("Include context lines")),
		mcp.WithNumber("context_lines", mcp.Description("Context line count")),
		mcp.WithBoolean("count_only", mcp.Description("Count matches only")),
		mcp.WithString("return_lines", mcp.Description("Return line numbers")),
		mcp.WithBoolean("create_backup", mcp.Description("Create backup")),
		mcp.WithBoolean("dry_run", mcp.Description("Preview without applying")),
		// multi_edit
		mcp.WithString("edits_json", mcp.Description("Edits array JSON")),
		// move/copy
		mcp.WithString("source_path", mcp.Description("Source for move/copy")),
		mcp.WithString("dest_path", mcp.Description("Destination for move/copy")),
		// delete
		mcp.WithBoolean("permanent", mcp.Description("Hard delete (default: soft)")),
		// analyze
		mcp.WithString("operation", mcp.Description("Analyze op: file/optimize/write/edit/delete")),
		// batch
		mcp.WithString("request_json", mcp.Description("Batch operations JSON")),
		mcp.WithString("pipeline_json", mcp.Description("Pipeline JSON")),
		mcp.WithString("rename_json", mcp.Description("Batch rename JSON")),
		// backup — uses "action" field internally, so we remap from backup_action
		mcp.WithString("backup_action", mcp.Description("Backup: list/info/compare/cleanup/restore/undo_last")),
		mcp.WithString("backup_id", mcp.Description("Backup ID")),
		mcp.WithString("file_path", mcp.Description("File path for backup compare/restore")),
		mcp.WithNumber("limit", mcp.Description("Max backup results")),
		mcp.WithString("filter_operation", mcp.Description("Filter by op type")),
		mcp.WithString("filter_path", mcp.Description("Filter by path")),
		mcp.WithNumber("newer_than_hours", mcp.Description("Backups newer than N hours")),
		mcp.WithNumber("older_than_days", mcp.Description("Cleanup: older than N days")),
		mcp.WithBoolean("preview", mcp.Description("Preview restore")),
		// wsl — uses "action" field internally, remap from wsl_action
		mcp.WithString("wsl_action", mcp.Description("WSL: sync/status/autosync_config/autosync_status")),
		mcp.WithString("wsl_path", mcp.Description("WSL path")),
		mcp.WithString("windows_path", mcp.Description("Windows path")),
		mcp.WithString("direction", mcp.Description("Sync direction")),
		mcp.WithBoolean("create_dirs", mcp.Description("Create dirs on sync")),
		mcp.WithString("filter_pattern", mcp.Description("WSL sync filter")),
		mcp.WithBoolean("enabled", mcp.Description("Enable auto-sync")),
		mcp.WithBoolean("sync_on_write", mcp.Description("Auto-sync on write")),
		mcp.WithBoolean("sync_on_edit", mcp.Description("Auto-sync on edit")),
		mcp.WithBoolean("silent", mcp.Description("Silent auto-sync")),
		// server_info — uses "action" field internally, remap from server_action
		mcp.WithString("server_action", mcp.Description("Info: help/stats/artifact")),
		mcp.WithString("topic", mcp.Description("Help topic")),
		mcp.WithString("sub_action", mcp.Description("Artifact: capture/write/info")),
	)

	s.AddTool(fsTool, auditWrap(engine, "fs", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		actionStr, err := request.RequireString("action")
		if err != nil {
			return mcp.NewToolResultError(
				"action is required. Valid: read_file, write_file, edit_file, multi_edit, " +
					"list_directory, search_files, analyze_operation, create_directory, " +
					"delete_file, move_file, copy_file, get_file_info, batch_operations, " +
					"backup, wsl, server_info"), nil
		}

		// For backup, wsl, server_info: remap sub-action params to "action" key
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			switch actionStr {
			case "backup":
				if ba, ok := args["backup_action"].(string); ok && ba != "" {
					args["action"] = ba
					request.Params.Arguments = args
				}
			case "wsl":
				if wa, ok := args["wsl_action"].(string); ok && wa != "" {
					args["action"] = wa
					request.Params.Arguments = args
				}
			case "server_info":
				if sa, ok := args["server_action"].(string); ok && sa != "" {
					args["action"] = sa
				} else if sa, ok := args["sub_action"].(string); ok && sa != "" {
					args["action"] = sa
				}
				request.Params.Arguments = args
			}
		}

		handler, ok := toolHandlers[actionStr]
		if !ok {
			return mcp.NewToolResultError(fmt.Sprintf(
				"Unknown action: %s. Valid: read_file, write_file, edit_file, multi_edit, "+
					"list_directory, search_files, analyze_operation, create_directory, "+
					"delete_file, move_file, copy_file, get_file_info, batch_operations, "+
					"backup, wsl, server_info", actionStr)), nil
		}

		// Remove "action" from args before dispatching — the target handler's
		// param validator doesn't know about "action" and will reject it.
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			if _, hasAction := args["action"]; hasAction {
				// Only strip "action" for tools that don't use it natively.
				// backup/wsl/server_info re-inject it above; strip the fs-level one.
				switch actionStr {
				case "backup", "wsl", "server_info":
					// keep "action" — already remapped from backup_action/wsl_action/server_action
				default:
					cleaned := make(map[string]interface{}, len(args))
					for k, v := range args {
						if k != "action" {
							cleaned[k] = v
						}
					}
					request.Params.Arguments = cleaned
				}
			}
		}

		return handler(ctx, request)
	}))
}

// firstCatalogSentence returns the first sentence of a tool description for
// the help() catalog. It skips "e.g." / "i.e." so those abbreviations do not
// truncate the line.
func firstCatalogSentence(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s)-1; i++ {
		if s[i] != '.' || s[i+1] != ' ' {
			continue
		}
		if i >= 3 {
			abbr := s[i-3 : i+1]
			if abbr == "e.g." || abbr == "i.e." {
				continue
			}
		}
		return s[:i+1]
	}
	return s
}

// renderToolCatalog builds the no-argument help response from the registered
// tools. Keeping discovery data here prevents the catalog from drifting when a
// tool is added, removed, or an alias is disabled.
func renderToolCatalog(reg *toolRegistry, detail string) (string, map[string]any) {
	all := reg.server.ListTools()
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	payload := map[string]any{"tools": names, "count": len(names), "detail": detail}

	if detail == detailSummary {
		text := strings.Join(names, "\n")
		payload["message"] = text
		return text, payload
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# MCP Filesystem Ultra v%s — %d registered tools\n\n", serverVersion, len(names)))
	sb.WriteString("## Filesystem scope\n")
	sb.WriteString("These tools operate on the real host filesystem visible to this MCP server. Runtime-native create_file, str_replace, view, or similar tools may target a different sandbox.\n")
	sb.WriteString("Do not use bash cat/head/tail/cut/ls/dir/grep/find/stat; call the matching tool instead (logs: read_file mode=tail max_lines=40).\n\n")
	sb.WriteString("## Host project workflow\n")
	sb.WriteString("1. First call list_allowed_directories (before any read). After the client changes Roots, call it again (no refresh_roots tool).\n")
	sb.WriteString("2. Then directory_tree or help(tool:\"X\") on demand — do not dump this catalog at startup.\n")
	sb.WriteString("3. Bind the project to one filesystem tool family; use filesystem-ultra for host project paths.\n")
	sb.WriteString("4. After every host mutation, verify independently with get_file_info or list_directory; use read_file when content matters.\n")
	sb.WriteString("5. If a known file reports 'not found', stop and confirm it with the host reader, then audit recent writes made through the failing tool family before retrying.\n")
	sb.WriteString("6. Disabled aliases (including create_file) and the fs super-tool are not registered here.\n\n")
	sb.WriteString("## Structured results\n")
	sb.WriteString("Schema-declared tools return structuredContent (status, truncated, hashes). Errors use a JSON envelope with retryable. Empty search is status=empty (not an error). Do not auto-retry when retryable is false. help(tool:\"X\") examples and enums come from the ToolContract.\n\n")
	sb.WriteString("## Registered tools\n")
	for _, name := range names {
		registered := all[name]
		description := firstCatalogSentence(registered.Tool.Description)
		sb.WriteString(fmt.Sprintf("- `%s` — %s\n", name, description))
	}
	sb.WriteString("\nCall help(tool:\"X\") for a tool's schema and curated examples.\n")
	if detail == detailFull {
		sb.WriteString("\n## Examples\n")
		for _, name := range names {
			ex := core.ContractExamples(name)
			if len(ex) == 0 {
				continue
			}
			sb.WriteString("\n### ")
			sb.WriteString(name)
			sb.WriteByte('\n')
			for _, e := range ex {
				sb.WriteString("- `")
				sb.WriteString(e)
				sb.WriteString("`\n")
			}
		}
	}
	text := sb.String()
	payload["message"] = text
	return text, payload
}

// registerHelpTool registers the standalone help discovery tool.
//
// Usage:
//   - help()           → dynamic catalog + host-filesystem workflow
//   - help(tool:"git") → schema + description + examples for that tool
//
// The per-tool output is generated from the registered mcp.Tool schema and
// the optional examples map populated by addTool(..., examples...) or the
// E4.1 ToolContract when addTool is called without examples.
func registerHelpTool(reg *toolRegistry) {
	helpTool := mcp.NewTool("help",
		mcp.WithTitleAnnotation("Server Help"),
		mcp.WithDescription("Returns tool catalog or per-tool signature. First call list_allowed_directories. Then project_map for orientation, then the specific tool. Use help(tool:\"X\") only when a parameter is missing. help() lists registered tools; do not dump the catalog at startup."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("tool", mcp.Description("Tool name (e.g. \"git\"). When set, returns that tool's schema + examples.")),
		mcp.WithString("detail", mcp.Description("summary|normal|full. Catalog only (no tool:). summary: names. full: catalog + examples. detail shapes structuredContent; compact-mode trims text."), mcp.Enum("summary", "normal", "full")),
	)
	helpTool = sealOpenWorld(helpTool)
	reg.server.AddTool(helpTool, func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, _ := request.Params.Arguments.(map[string]any)
		name, _ := args["tool"].(string)
		detail := parseDetailArg(args)
		if name == "" {
			text, payload := renderToolCatalog(reg, detail)
			if engine := reg.engine; engine != nil && engine.IsCompactMode() && detail != detailNormal && len(text) > 2000 {
				text = text[:2000] + "\n…"
			}
			return mcp.NewToolResultStructured(payload, text), nil
		}

		// Find the tool in the registry
		all := reg.server.ListTools()
		st, ok := all[name]
		if !ok {
			return usageError(
					fmt.Sprintf("no tool named %q registered on this server", name),
					`help()  // for the catalog`),
				nil
		}

		// Render description + schema (from InputSchema JSON) + examples.
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("## %s\n\n", st.Tool.Name))
		if d := st.Tool.Description; d != "" {
			sb.WriteString(d)
			sb.WriteString("\n\n")
		}

		// Schema dump — marshal compactly, omit noise. The InputSchema is a
		// map[string]any with "type":"object", "properties":..., "required":[...].
		if raw, err := json.MarshalIndent(st.Tool.InputSchema, "", "  "); err == nil {
			sb.WriteString("### Parameters\n```json\n")
			sb.Write(raw)
			sb.WriteString("\n```\n\n")
		}

		if c, ok := core.Contract(name); ok {
			keys := make([]string, 0, len(c.Params))
			for k := range c.Params {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var enumLines []string
			for _, k := range keys {
				if e := c.Params[k].Enum; len(e) > 0 {
					enumLines = append(enumLines, fmt.Sprintf("- `%s`: %s", k, strings.Join(e, " | ")))
				}
			}
			if len(enumLines) > 0 {
				sb.WriteString("### Contract enums\n")
				sb.WriteString(strings.Join(enumLines, "\n"))
				sb.WriteString("\n\n")
			}
		}

		if examples, ok := reg.toolExamples[name]; ok && len(examples) > 0 {
			sb.WriteString("### Examples\n")
			for _, ex := range examples {
				sb.WriteString("- `")
				sb.WriteString(ex)
				sb.WriteString("`\n")
			}
			sb.WriteString("\n")
		} else {
			// Stable order for any "discover all tools" use
			names := make([]string, 0, len(all))
			for k := range all {
				names = append(names, k)
			}
			sort.Strings(names)
			_ = names // future: emit cross-references
		}

		return mcp.NewToolResultText(sb.String()), nil
	})
}
