package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mcp/filesystem-ultra/core"
)

// registerSearchTools registers list_directory, search_files, analyze_operation
// jsonPageLimit keeps the JSON listing on the engine's own cap (limit 0)
// while the page still fits it, so the shared directory cache entry is used.
// A smaller page is only requested when the structured budget needs it.
func jsonPageLimit(engine *core.UltraFastEngine, limit int) int {
	if engine == nil {
		return limit
	}
	if cap := engine.GetMaxListItems(); cap > 0 && limit >= cap {
		return 0
	}
	return limit
}

func registerSearchTools(reg *toolRegistry) {
	engine := reg.engine

	// ============================================================================
	// 4. list_directory — List directory (consolidated: mcp_list + list_directory)
	// ============================================================================
	listDirTool := mcp.NewTool("list_directory",
		mcp.WithTitleAnnotation("List Directory"),
		mcp.WithRawOutputSchema(listDirectoryOutputSchema),
		mcp.WithDescription("list_directory — List directory contents on the real host filesystem; use it to verify a host creation/edit independently. "+
			"Replaces bash ls/dir/tree/find/wc — NEVER use the shell. "+
			"output_format: 'compact' (default), 'json', 'tree', 'sizes', 'lines' (recursive newline counts; include filters extensions). "+
			"Related: search_files, read_file, edit_file, create_directory, batch_operations."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to directory (WSL or Windows format)")),
		mcp.WithString("output_format", mcp.Description("Output format: 'compact' (default), 'json', 'tree' (recursive tree), 'sizes', 'lines' (newline counts, replaces find|wc -l)")),
		mcp.WithString("include", mcp.Description("lines only: comma-separated extensions or globs (.cs,.json,*.csproj). Empty counts text files.")),
		mcp.WithNumber("max_depth", mcp.Description("Recursion depth for output_format:'tree' (default: 2)")),
		mcp.WithString("exclude", mcp.Description("JSON array or comma-separated globs to skip in tree")),
		mcp.WithBoolean("respect_ignore", mcp.Description("Honor .gitignore/.cursorignore/.fsultraignore in tree (default: true)")),
		mcp.WithNumber("max_nodes", mcp.Description("Page size for the compact listing, and the node cap for tree and lines (default: 500). Compact text uses the same page as structuredContent; continue with offset.")),
		mcp.WithNumber("offset", mcp.Description("0-based index into the sorted listing. Continuation.offset is the next index.")),
	)
	reg.listDirHandler = auditWrap(engine, "list_directory", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid path: %v", err)), nil
		}

		outputFormat := ""
		maxDepth := 2
		depthExplicit := false
		maxNodes := 500
		offset := 0
		respectIgnore := true
		var include []string
		detail := detailNormal
		var exclude []string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			detail = parseDetailArg(args)
			if of, ok := args["output_format"].(string); ok {
				outputFormat = of
			}
			if md, ok := args["max_depth"].(float64); ok && md > 0 {
				maxDepth = int(md)
				depthExplicit = true
			}
			if inc, ok := args["include"].(string); ok && inc != "" {
				include = core.ParseFileTypeFilters(inc)
			}
			if mn, ok := args["max_nodes"].(float64); ok && mn > 0 {
				maxNodes = int(mn)
			}
			if off, ok := args["offset"].(float64); ok && off > 0 {
				offset = int(off)
			}
			if ri, ok := args["respect_ignore"].(bool); ok {
				respectIgnore = ri
			}
			exclude = parseExcludeArg(args["exclude"])
			if request.Params.Name == "directory_tree" && outputFormat == "" {
				outputFormat = "tree"
			}
		} else if request.Params.Name == "directory_tree" {
			outputFormat = "tree"
		}

		format := outputFormat
		if format == "" {
			format = "compact"
		}
		isTree := outputFormat == "tree" || request.Params.Name == "directory_tree"

		// One listing page: the text the client reads and the structured
		// entries of the SAME page. fetchPage takes the page size, so the
		// structured budget can ask for a smaller page when the JSON of a
		// full page would not fit.
		type listPage struct {
			listing   string
			entries   []map[string]any
			jsonPath  string
			truncated bool
			hidden    int
		}

		pageLimit := maxNodes
		switch outputFormat {
		case "json", "sizes":
			// The JSON listing honours the engine cap, not max_nodes.
			pageLimit = engine.GetMaxListItems()
			if pageLimit <= 0 {
				pageLimit = core.MaxListItems
			}
		case "tree", "lines":
			pageLimit = maxNodes
		default:
			pageLimit = compactPageLimit(engine, maxNodes)
		}

		fetchPage := func(limit int) (listPage, error) {
			p := listPage{}
			var listing string
			var pageErr error
			hiddenCount := 0
			treeTruncated := false
			var trEntries []core.TreeEntry
			var censusEntries []core.LineCountEntry
			switch outputFormat {
			case "json":
				listing, pageErr = engine.ListDirectoryJSONPage(ctx, path, offset, jsonPageLimit(engine, limit))
			case "tree":
				treeFormat := "json"
				if request.Params.Name == "directory_tree" {
					treeFormat = "compact"
				}
				walkNodes := limit
				if offset > 0 {
					walkNodes = limit + offset
				}
				tr, treeErr := engine.ListDirectoryTreeResult(ctx, core.NormalizePath(path), core.TreeOpts{
					MaxDepth: maxDepth, MaxNodes: walkNodes, Exclude: exclude, RespectIgnore: respectIgnore, Format: treeFormat,
				})
				listing, pageErr = tr.Text, treeErr
				hiddenCount = tr.HiddenCount
				treeTruncated = tr.Truncated
				trEntries = tr.Entries
			case "sizes":
				listing, pageErr = engine.ListDirectoryJSONPage(ctx, path, offset, jsonPageLimit(engine, limit))
			case "lines":
				depth := 0
				if depthExplicit {
					depth = maxDepth
				}
				census, censusErr := engine.ListLineCounts(ctx, path, core.LineCountOpts{
					MaxDepth: depth, MaxNodes: limit, Include: include, Exclude: exclude, RespectIgnore: respectIgnore,
				})
				listing, pageErr = census.Text, censusErr
				treeTruncated = census.Truncated
				censusEntries = census.Entries
			default: // "" / "compact" / "text" — one page, same limit as structuredContent
				listing, pageErr = engine.ListDirectoryJSONPage(ctx, path, offset, limit)
			}
			if pageErr != nil {
				return p, pageErr
			}
			truncated := contentWasTruncated(listing) || treeTruncated
			var entries []map[string]any
			jsonPath := path
			if format == "json" || format == "sizes" {
				if pth, ents, tr, ok := parseListJSON(listing); ok {
					jsonPath, entries, truncated = pth, ents, truncated || tr
				}
			} else if format == "compact" || format == "text" {
				if pth, ents, total, tr, ok := parseListPage(listing); ok {
					var pageText string
					pageText, ents, tr = fitCompactListing(engine.IsCompactMode(), pth, ents, total, offset, tr)
					stripListingProtection(ents)
					listing = pageText
					jsonPath, entries, truncated = pth, ents, tr
				}
			}
			if format == "lines" {
				entries = make([]map[string]any, 0, len(censusEntries))
				for _, entry := range censusEntries {
					entries = append(entries, map[string]any{"path": entry.Path, "lines": entry.Lines})
				}
			}
			if isTree && trEntries != nil {
				if offset > 0 {
					if offset >= len(trEntries) {
						trEntries = nil
					} else {
						trEntries = trEntries[offset:]
					}
				}
				if len(trEntries) > maxNodes {
					trEntries = trEntries[:maxNodes]
					truncated = true
				}
				entries = treeEntriesToMaps(trEntries, detail)
				if detail == detailSummary {
					listing = treeSummaryText(trEntries)
				}
			}
			p.listing = listing
			p.entries = entries
			p.jsonPath = jsonPath
			p.truncated = truncated
			p.hidden = hiddenCount
			return p, nil
		}

		assemble := func(p listPage) (map[string]any, string) {
			text := p.listing
			entries := p.entries
			truncated := p.truncated
			// A fitted compact page already carries the offset footer. Shrinking
			// it again would replace that footer with "narrow the path".
			if len(text) > claudeSpillChars && !strings.Contains(text, "continue with offset:") {
				var spilled bool
				text, entries, spilled = shrinkListingSpill(p.jsonPath, format, text, entries)
				if spilled {
					truncated = true
				}
			}
			sc := listStructured(p.jsonPath, format, text, entries, truncated, p.hidden, isTree)
			if truncated {
				next := offset + len(entries)
				sc["continuation"] = map[string]any{
					"offset": next,
					"hint":   fmt.Sprintf("Continue with the same path and offset:%d. Entries are sorted by name. Do not raise max_nodes to recover a cut page.", next),
				}
				sc["message"] = text
				sc["truncated"] = true
				sc["status"] = statusTruncated
				if entries != nil {
					sc["entries"] = entries
					sc["entry_count"] = len(entries)
				}
			}
			if engine.IsCompactMode() && detail != detailNormal && len(text) > 2000 {
				text = text[:2000] + "\n…"
			}
			return sc, text
		}

		page, pageErr := fetchPage(pageLimit)
		if pageErr != nil {
			return mcp.NewToolResultError(formatToolError(pageErr)), nil
		}
		sc, text := assemble(page)
		// The text block is capped, but the JSON beside it repeats the page.
		// When the JSON would spill, ask for a smaller page: the text and the
		// entries stay on the SAME page, and the continuation keeps the cursor.
		for attempts := 0; structuredJSONSize(sc) > claudeSpillChars && pageLimit > 1; attempts++ {
			nextLimit := pageLimit / 2
			if nextLimit < 1 {
				nextLimit = 1
			}
			if nextLimit >= pageLimit {
				break
			}
			candidate, candErr := fetchPage(nextLimit)
			if candErr != nil {
				break
			}
			candidateSC, candidateText := assemble(candidate)
			if structuredJSONSize(candidateSC) >= structuredJSONSize(sc) {
				break
			}
			pageLimit = nextLimit
			page, sc, text = candidate, candidateSC, candidateText
			if pageLimit == 1 {
				break
			}
		}
		// Last resort: one entry can still be huge. Cut the listing text and
		// drop the entries so the payload fits; the cursor points back at this
		// page because the entries it would have shown are not here.
		if structuredJSONSize(sc) > claudeSpillChars {
			sc, text = cutListingToBudget(sc, text, offset, claudeSpillChars)
		}
		entryCount := len(page.entries)
		truncatedFlag := page.truncated
		if v, ok := sc["entry_count"].(int); ok {
			entryCount = v
		}
		if v, ok := sc["truncated"].(bool); ok {
			truncatedFlag = v
		}
		// --response-mode=structured keeps the listing once, in
		// structuredContent.entries; the text block becomes a brief summary.
		sc, text = finishBody(engine, sc, text, listingSummary(page.jsonPath, entryCount, truncatedFlag))
		return mcp.NewToolResultStructured(sc, text), nil
	})
	reg.addTool(listDirTool, reg.listDirHandler)

	dirTreeTool := mcp.NewTool("directory_tree",
		mcp.WithTitleAnnotation("Directory Tree"),
		mcp.WithRawOutputSchema(listDirectoryOutputSchema),
		mcp.WithDescription("directory_tree — Recursive compact tree of a directory. Alias of list_directory with output_format=tree. "+
			"Call after list_allowed_directories to explore. Defaults: respect_ignore=true, max_depth=2, max_nodes=500. "+
			"structuredContent includes truncated and hidden_count. Related: list_directory, search_files, read_file."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to directory")),
		mcp.WithString("output_format", mcp.Description("tree (default compact) or json")),
		mcp.WithNumber("max_depth", mcp.Description("Recursion depth (default: 2)")),
		mcp.WithString("exclude", mcp.Description("JSON array or comma-separated globs to skip")),
		mcp.WithBoolean("respect_ignore", mcp.Description("Honor gitignore-style files (default: true)")),
		mcp.WithNumber("max_nodes", mcp.Description("Cap nodes (default: 500)")),
		mcp.WithNumber("offset", mcp.Description("0-based index into the sorted preorder. Continuation.offset is the next index.")),
		mcp.WithString("detail", mcp.Description("summary|normal|full. summary: paths + truncated/hidden_count. full: include sizes. detail shapes structuredContent; compact-mode trims text."), mcp.Enum("summary", "normal", "full")),
	)
	reg.addTool(dirTreeTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			if of, _ := args["output_format"].(string); of == "" {
				args["output_format"] = "tree"
			}
			request.Params.Arguments = args
		} else {
			request.Params.Arguments = map[string]interface{}{"output_format": "tree"}
		}
		request.Params.Name = "directory_tree"
		return reg.listDirHandler(ctx, request)
	})

	// ============================================================================
	// 5. search_files — Search files (consolidated: mcp_search + smart_search + advanced_text_search + count_occurrences)
	// ============================================================================
	searchFilesTool := mcp.NewTool("search_files",
		mcp.WithTitleAnnotation("Search Files"),
		mcp.WithRawOutputSchema(searchFilesOutputSchema),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription("search_files — Omitted include_content searches content; a filename glob (* ? [) searches names only; explicit include_content:false searches names only. "+
			"Search and find files by name or content. Replaces bash grep/find/rg — NEVER use the shell. "+
			"Honors .gitignore by default (no_ignore=false). Cap with max_results. structuredContent includes truncated and hidden_count. "+
			"Supports regex, count_only, include_content, include_context. "+
			"Default output is grouped ripgrep-style (path header, then line:text) in the text block and in structuredContent.matches (path once, then hits[]). Pass output_format:\"text\" for the legacy verbose layout that repeats the path. "+
			"Use search_files to find, then edit_file to modify. Related: edit_file, read_file, multi_edit, batch_operations."),
		mcp.WithString("path", mcp.Required(), mcp.Description("Base directory or file (WSL or Windows format)")),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Regex or literal pattern")),
		mcp.WithBoolean("include_content", mcp.Description("Search file contents. Omitted: content, unless the pattern is a filename glob (* ? [) and not a regex (*.go, file?.txt, and Reports.* stay names; preview.*range and non-glob metacharacters \\ | + ( ) { } ^ $ search content). A non-empty include searches content. Explicit false: names only. Empty results name the scope (contenido or nombres).")),
		mcp.WithString("file_types", mcp.Description("Comma-separated file extensions (e.g., '.go,.txt')")),
		mcp.WithString("include", mcp.Description("Glob filter. Comma-separated globs (*.go, *.ts) or brace alternatives ({A.cs,B.cs}, {Test,ObservacionesPedido}/*.razor, *.{go,razor}). Commas inside {} are alternatives, not separators. * does not cross /. ** matches any depth. A pattern with / is relative to path. Invalid globs, unbalanced braces, empty alternatives, and more than 64 expansions return VALIDATION (retryable:false), not an empty search. file_types does not expand braces. When both filters are set, their intersection is used in all search modes.")),
		mcp.WithBoolean("case_sensitive", mcp.Description("Case sensitive search (default: true)")),
		mcp.WithBoolean("whole_word", mcp.Description("Match whole words only (default: false)")),
		mcp.WithBoolean("include_context", mcp.Description("Include context lines (default: false)")),
		mcp.WithNumber("context_lines", mcp.Description("Number of surrounding lines (default: 3). Passing a positive value enables context unless include_context:false is explicit. Structured hits include context and context_line_numbers.")),
		mcp.WithBoolean("count_only", mcp.Description("Count pattern occurrences without listing hits (default: false). Do not combine with detail=full; count_only is a total, not a page.")),
		mcp.WithString("return_lines", mcp.Description("Return line numbers of count matches (true/false, for count_only mode)")),
		mcp.WithString("output_format", mcp.Description("Output format. Omit for grouped path + line:text (including context). 'text' = legacy verbose with emojis. 'json' = structured.")),
		mcp.WithString("output", mcp.Description("Alias for output_format. Accepts 'text' or 'json'. Legacy values 'content'|'files_with_matches'|'count' are NOT implemented and fall through to the default text branch.")),
		mcp.WithNumber("max_results", mcp.Description("Page size. Filename search: matching filenames. Content search: matching lines. Omitted: 40. Explicit values are honored up to --max-search-results (default 1000). Pair with offset to continue.")),
		mcp.WithNumber("offset", mcp.Description("0-based index into the stable result list (path, line). Default 0. When truncated, structured continuation includes the next offset.")),
		mcp.WithBoolean("no_ignore", mcp.Description("If true, do not honor .gitignore/.cursorignore (default: false)")),
		mcp.WithString("detail", mcp.Description("summary|normal|full. summary: paths + count. full: keep snippets. detail shapes structuredContent; compact-mode trims text."), mcp.Enum("summary", "normal", "full")),
	)
	reg.searchFilesHandler = auditWrap(engine, "search_files", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// Normalize WSL/Windows paths (Bug #19: was missing, causing /mnt/c/ → C:\mnt\c\)
		path = core.NormalizePath(path)

		pattern, err := request.RequireString("pattern")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		// Extract optional parameters
		countOnly := false
		includeContent := false
		includeContentSet := false
		caseSensitive := true // Bug #32: default is case-sensitive (true), user must explicitly set false
		wholeWord := false
		includeContext := false
		contextLines := 3
		var fileTypes []string
		var include []string
		returnLines := false
		outputFormat := ""     // empty → engine defaults to "auto"; explicit "text" preserves legacy verbose/compact
		contentIntent := false // content-only params passed → content search implied
		noIgnore := false
		maxResults := 0
		offset := 0
		detail := detailNormal

		if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
			detail = parseDetailArg(args)
			if co, ok := args["count_only"].(bool); ok {
				countOnly = co
			}
			if ic, ok := args["include_content"].(bool); ok {
				includeContent = ic
				includeContentSet = true
			}
			if cs, ok := args["case_sensitive"].(bool); ok {
				caseSensitive = cs
			}
			if ww, ok := args["whole_word"].(bool); ok {
				wholeWord = ww
			}
			if ic, ok := args["include_context"].(bool); ok {
				includeContext = ic
			}
			if cl, ok := args["context_lines"].(float64); ok {
				contextLines = int(cl)
				if _, explicit := args["include_context"]; !explicit {
					includeContext = contextLines > 0
				}
			}
			if ft, ok := args["file_types"].(string); ok && ft != "" {
				fileTypes = core.ParseFileTypeFilters(ft)
			}
			if inc, ok := args["include"].(string); ok && inc != "" {
				expanded, expErr := core.ExpandIncludeFilter(inc)
				if expErr != nil {
					return validationResult(expErr.Error(), "include", "comma-separated globs; {a,b} alternatives; commas inside braces are not separators"), nil
				}
				include = expanded
			}
			if rl, ok := args["return_lines"].(string); ok {
				returnLines = (rl == "true" || rl == "True" || rl == "TRUE")
			} else if rl, ok := args["return_lines"].(bool); ok {
				returnLines = rl
			}
			if of, ok := args["output_format"].(string); ok {
				outputFormat = of
				contentIntent = true
			} else if out, ok := args["output"].(string); ok {
				// "output" is the ripgrep-compatible alias for output_format
				outputFormat = out
				contentIntent = true
			}
			if _, ok := args["context_lines"]; ok {
				contentIntent = true
			}
			if ni, ok := args["no_ignore"].(bool); ok {
				noIgnore = ni
			}
			if mr, ok := args["max_results"].(float64); ok && mr > 0 {
				maxResults = int(mr)
			}
			ceiling := 0
			if cfg := engine.GetConfig(); cfg != nil {
				ceiling = cfg.MaxSearchResults
			}
			maxResults = core.SearchPageSize(ceiling, maxResults)
			if off, ok := args["offset"].(float64); ok && off > 0 {
				offset = int(off)
			}
		}

		// Omitted include_content searches content. A filename glob stays
		// names-only; a regex (.* in the middle, +, other non-glob
		// metacharacters) does not. A non-empty include implies content.
		// Explicit false stays names-only unless a later guard forces content.
		if !includeContentSet {
			includeContent = core.SearchContentByDefault(pattern, len(include) > 0)
		}

		// v4.5.24 false-negative guards:
		// (1) path is a regular FILE → filename search is meaningless, force content search.
		// (2) content-only params (output_format/output/context_lines) without
		//     include_content imply content-search intent — honor it instead of
		//     silently ignoring them in the filename-only SmartSearch path.
		if !includeContent {
			if contentIntent {
				includeContent = true
			} else if st, statErr := os.Stat(path); statErr == nil && !st.IsDir() {
				includeContent = true
			} else if detail == detailFull && !countOnly {
				includeContent = true
			}
		}

		searched := "filename"
		if countOnly {
			searched = "count"
		} else if includeContent {
			searched = "content"
		}
		scope := map[string]any{"path": path, "pattern": pattern, "include_content": includeContent, "count_only": countOnly, "offset": offset, "max_results": maxResults, "searched": searched}
		out, err := engine.SearchFiles(ctx, core.SearchOptions{
			Path: path, Pattern: pattern, FileTypes: fileTypes, Include: include,
			CaseSensitive: caseSensitive, WholeWord: wholeWord, IncludeContent: includeContent,
			IncludeContext: includeContext, ContextLines: contextLines, CountOnly: countOnly,
			ReturnLines: returnLines, NoIgnore: noIgnore, MaxResults: maxResults, Offset: offset, OutputFormat: outputFormat,
		})
		if err != nil {
			return mcp.NewToolResultError(formatToolError(err)), nil
		}
		if engineTextIsError(out.Text) {
			return mcp.NewToolResultError(out.Text), nil
		}
		out = shrinkSearchToSpill(out, claudeSpillChars)
		capped := capSearchOutput(out.Text, engine)
		extraTrunc := capped != out.Text
		out.Text = capped
		if extraTrunc {
			out.Truncated = true
			if out.TruncReason == "" {
				out.TruncReason = "byte_budget"
			}
		}
		if !includeContent && !countOnly && len(out.Text) > 8000 && len(fileTypes) == 0 && len(include) == 0 {
			out.Text += "\n\n💡 hint: this search returned many matches across many files. Next time, pass `file_types` (e.g. \".razor,.cs\") or `include` to skip unrelated trees and keep latency under 1s."
		}
		sc := searchStructuredFromOutcome(out, scope, extraTrunc)
		text := out.Text
		sc, text = applySearchDetail(sc, text, detail)
		// --response-mode=structured keeps the hits once, in
		// structuredContent.matches; the text block becomes a brief summary.
		msg, _ := sc["message"].(string)
		sc, text = finishBody(engine, sc, text, searchBodySummary(msg))
		// Text is already within claudeSpillChars. structuredContent repeats
		// the hits and its JSON can still spill; cut matches, keep the hint.
		sc = fitSearchStructured(sc, claudeSpillChars)
		// Group after the byte-budget fit, which pages a flat hit list.
		// Content hits then state each path once.
		sc = groupSearchMatches(sc)
		return mcp.NewToolResultStructured(sc, text), nil
	})
	reg.addTool(searchFilesTool, reg.searchFilesHandler)

	// ============================================================================
	// 6. analyze_operation — Analyze operations (Plan Mode / dry-run)
	// ============================================================================
	analyzeOpTool := mcp.NewTool("analyze_operation",
		mcp.WithTitleAnnotation("Analyze Operation"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription("analyze_operation — Dry-run preview before executing. Operations: file, optimize, write, edit, delete. "+
			"Related: edit_file, multi_edit, search_files, batch_operations, backup."),
		mcp.WithString("operation", mcp.Required(), mcp.Description("Operation to analyze: file, optimize, write, edit, delete"), mcp.Enum("file", "optimize", "write", "edit", "delete")),
		mcp.WithString("path", mcp.Required(), mcp.Description("Path to the file")),
		mcp.WithString("content", mcp.Description("Content for write analysis")),
		mcp.WithString("old_text", mcp.Description("Text to be replaced (for edit analysis)")),
		mcp.WithString("new_text", mcp.Description("Replacement text (for edit analysis)")),
	)
	reg.addTool(analyzeOpTool, auditWrap(engine, "analyze_operation", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		operation, err := request.RequireString("operation")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid operation: %v", err)), nil
		}
		path, err := request.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid path: %v", err)), nil
		}

		switch operation {
		case "file":
			analysis, err := engine.GetFileAnalysis(ctx, path)
			if err != nil {
				return mcp.NewToolResultError(formatToolError(err)), nil
			}
			return mcp.NewToolResultText(analysis), nil

		case "optimize":
			suggestion, err := engine.GetOptimizationSuggestion(ctx, path)
			if err != nil {
				return mcp.NewToolResultError(formatToolError(err)), nil
			}
			return mcp.NewToolResultText(suggestion), nil

		case "write":
			content := ""
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if c, ok := args["content"].(string); ok {
					content = c
				}
			}
			if content == "" {
				return mcp.NewToolResultError("content parameter is required for write analysis"), nil
			}
			analysis, err := engine.AnalyzeWriteChange(ctx, path, content)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Analysis failed: %v", err)), nil
			}
			return mcp.NewToolResultText(formatChangeAnalysis(analysis)), nil

		case "edit":
			oldText := ""
			newText := ""
			if args, ok := request.Params.Arguments.(map[string]interface{}); ok {
				if ot, ok := args["old_text"].(string); ok {
					oldText = ot
				}
				if nt, ok := args["new_text"].(string); ok {
					newText = nt
				}
			}
			if oldText == "" {
				return mcp.NewToolResultError("old_text parameter is required for edit analysis"), nil
			}
			analysis, err := engine.AnalyzeEditChange(ctx, path, oldText, newText)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Analysis failed: %v", err)), nil
			}
			return mcp.NewToolResultText(formatChangeAnalysis(analysis)), nil

		case "delete":
			analysis, err := engine.AnalyzeDeleteChange(ctx, path)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Analysis failed: %v", err)), nil
			}
			return mcp.NewToolResultText(formatChangeAnalysis(analysis)), nil

		default:
			return mcp.NewToolResultError(fmt.Sprintf("Unknown operation: %s. Valid: file, optimize, write, edit, delete", operation)), nil
		}
	}))
}

// capSearchOutput truncates a search_files response if it exceeds the configured
// output cap. Appends a marker so the model knows the response was truncated
// and how to recover (count_only:true or a narrower path).
//
// Improvement M1+M2: prevents accidental multi-MB responses that waste tokens
// (a single 2.28MB search response was observed in the proxy log, costing
// ~570K output tokens).
func parseExcludeArg(v interface{}) []string {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case []interface{}:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return t
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil
		}
		if strings.HasPrefix(s, "[") {
			var arr []string
			if err := json.Unmarshal([]byte(s), &arr); err == nil {
				return arr
			}
		}
		parts := strings.Split(s, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

func shrinkSearchToSpill(out core.SearchOutcome, limit int) core.SearchOutcome {
	if len(out.Text) <= limit || len(out.Matches) == 0 {
		return out
	}
	var body strings.Builder
	last := ""
	kept := 0
	for i, m := range out.Matches {
		var piece strings.Builder
		if m.File != last {
			piece.WriteString(m.File)
			piece.WriteByte('\n')
		}
		fmt.Fprintf(&piece, "  %d:%s\n", m.LineNumber, strings.TrimRight(m.Line, "\r\n"))
		for _, c := range m.Context {
			piece.WriteString(c)
			piece.WriteByte('\n')
		}
		if body.Len()+piece.Len()+32 > limit && i > 0 {
			break
		}
		body.WriteString(piece.String())
		last = m.File
		kept = i + 1
	}
	if kept == 0 {
		kept = 1
	}
	if kept >= len(out.Matches) && len(out.Text) <= limit {
		return out
	}
	if kept > len(out.Matches) {
		kept = len(out.Matches)
	}
	out.Matches = out.Matches[:kept]
	out.Truncated = true
	if out.TruncReason == "" {
		out.TruncReason = "byte_budget"
	}
	out.NextOffset = out.Offset + kept
	total := out.MatchCount
	if total < kept {
		total = kept
	}
	if total > kept {
		out.Text = fmt.Sprintf("%d matches (showing %d)\n%s", total, kept, body.String())
	} else {
		out.Text = fmt.Sprintf("%d matches\n%s", kept, body.String())
	}
	if len(out.Text) > limit {
		cut := utf8SafeEnd(out.Text, limit)
		if i := strings.LastIndex(out.Text[:cut], "\n"); i > 0 {
			out.Text = out.Text[:i]
			out.Text += "\n[text cut to stay within 50000 bytes; continue with the offset in continuation]"
		} else {
			out.Text = out.Text[:cut]
			out.Text += "\n[line cut to stay within 50000 bytes; read_file that path with start_line and byte_offset. The search offset does not recover the tail of this line.]"
		}
	}
	return out
}

func shrinkListingSpill(path, format, text string, entries []map[string]any) (string, []map[string]any, bool) {
	if len(text) <= claudeSpillChars {
		return text, entries, false
	}
	if (format == "json" || format == "sizes") && len(entries) > 0 {
		return shrinkJSONListing(path, entries)
	}
	return shrinkPlainListing(text, entries)
}

func shrinkJSONListing(path string, entries []map[string]any) (string, []map[string]any, bool) {
	lo, hi := 1, len(entries)
	best := 0
	bestText := ""
	for lo <= hi {
		mid := (lo + hi) / 2
		payload := map[string]any{
			"path": path, "total": len(entries), "truncated": mid < len(entries), "entries": entries[:mid],
		}
		b, err := json.Marshal(payload)
		if err != nil || len(b) > claudeSpillChars {
			hi = mid - 1
			continue
		}
		best = mid
		bestText = string(b)
		lo = mid + 1
	}
	if best == 0 || bestText == "" {
		return "listing text exceeded 50000 characters; narrow the path", nil, true
	}
	if best >= len(entries) {
		return bestText, entries, false
	}
	return bestText, entries[:best], true
}

func shrinkPlainListing(text string, entries []map[string]any) (string, []map[string]any, bool) {
	budget := claudeSpillChars - 180
	if budget < 1 {
		budget = 1
	}
	cut := text
	if len(cut) > budget {
		end := utf8SafeEnd(cut, budget)
		if i := strings.LastIndex(cut[:end], "\n"); i > 0 {
			cut = cut[:i]
		} else {
			cut = cut[:end]
		}
	}
	keptLines := 1
	if cut != "" {
		keptLines = strings.Count(cut, "\n") + 1
	}
	if len(entries) > keptLines {
		entries = entries[:keptLines]
	}
	return cut + "\n[truncated: text exceeded 50000 characters; narrow the path]", entries, true
}

func capSearchOutput(text string, engine *core.UltraFastEngine) string {
	maxBytes := core.DefaultMaxSearchOutputBytes
	if cfg := engine.GetConfig(); cfg != nil && cfg.MaxSearchOutputBytes > 0 {
		maxBytes = cfg.MaxSearchOutputBytes
	}
	if len(text) <= maxBytes {
		return text
	}
	truncated := text[:maxBytes]
	marker := fmt.Sprintf("\n\n⚠️ truncated: response exceeded %d KB. Use count_only:true or narrow the path/pattern.\n", maxBytes/1024)
	return truncated + marker
}
