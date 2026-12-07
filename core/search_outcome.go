package core

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// SearchOutcome is the typed search result. Handlers must publish
// structuredContent from these fields — never by scraping Text.
type SearchOutcome struct {
	Text         string
	Matches      []SearchMatch
	MatchCount   int
	Truncated    bool
	HiddenCount  int
	Hidden       HiddenBreakdown
	FilenameOnly bool
	Offset       int
	NextOffset   int
	TruncReason  string
	ExactTotal   bool
}

// HiddenBreakdown counts the entries a search walk skipped, by reason.
//
// The search payload used to publish a single hidden_count, documented as
// "entries skipped by .gitignore/.cursorignore/.fsultraignore (0 when
// no_ignore:true)". That was not accurate: the count also included secret
// paths and the hardcoded build/cache directories, and BOTH of those are
// skipped in every mode — no_ignore:true does not disable them. A client
// could therefore not tell a trustworthy 0 from a count that only reflected
// build directories (issue #31).
//
// The breakdown answers exactly that question: ignored is the only bucket
// that no_ignore:true turns off, so a 0 in the other two means the search
// really did look everywhere it was allowed to look.
type HiddenBreakdown struct {
	// Ignored: entries skipped by .gitignore / .cursorignore / .fsultraignore.
	Ignored int `json:"ignored"`
	// Secret: entries skipped because they are secret paths.
	Secret int `json:"secret"`
	// BuildDir: entries skipped because they are inside a hardcoded build or
	// cache directory (node_modules, dist, target, bin, obj, …).
	BuildDir int `json:"build_dir"`
}

// Total returns the number of skipped entries (the sum of every bucket).
func (h HiddenBreakdown) Total() int {
	return h.Ignored + h.Secret + h.BuildDir
}

// Add records one skipped entry with the given reason.
func (h *HiddenBreakdown) Add(reason SkipReason) {
	switch reason {
	case SkipReasonIgnored:
		h.Ignored++
	case SkipReasonSecret:
		h.Secret++
	case SkipReasonBuildDir:
		h.BuildDir++
	}
}

// Map renders the breakdown for the structured payload.
func (h HiddenBreakdown) Map() map[string]any {
	return map[string]any{
		"ignored":   h.Ignored,
		"secret":    h.Secret,
		"build_dir": h.BuildDir,
	}
}

func (e *UltraFastEngine) searchPageSize(requested int) int {
	ceiling := 0
	if e != nil && e.config != nil {
		ceiling = e.config.MaxSearchResults
	}
	return SearchPageSize(ceiling, requested)
}

// SearchFiles runs filename, content, or count search and returns a typed outcome.
func (e *UltraFastEngine) SearchFiles(ctx context.Context, opts SearchOptions) (SearchOutcome, error) {
	if opts.CountOnly {
		return e.searchCountOutcome(ctx, opts)
	}
	if opts.IncludeContent || opts.WholeWord || opts.IncludeContext {
		return e.advancedSearchOutcomeFromOpts(ctx, opts)
	}
	return e.filenameSearchOutcome(ctx, opts)
}

func (e *UltraFastEngine) searchCountOutcome(ctx context.Context, opts SearchOptions) (SearchOutcome, error) {
	text, n, err := e.countOccurrencesOpts(ctx, opts)
	if err != nil {
		return SearchOutcome{}, err
	}
	return SearchOutcome{Text: text, MatchCount: n, Matches: []SearchMatch{}, ExactTotal: true}, nil
}

func (e *UltraFastEngine) filenameSearchOutcome(ctx context.Context, opts SearchOptions) (SearchOutcome, error) {
	if err := e.acquireOperation(ctx, "search"); err != nil {
		return SearchOutcome{}, err
	}
	start := time.Now()
	defer e.releaseOperation("search", start)

	path := NormalizePath(opts.Path)
	pattern := opts.Pattern
	if path == "" || pattern == "" {
		return SearchOutcome{Text: "❌ Error: path and pattern are required", FilenameOnly: true}, nil
	}
	validPath, err := e.validatePath(path)
	if err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: Path error: %v", err), FilenameOnly: true}, nil
	}
	workingDir, _ := os.Getwd()
	hookCtx := &HookContext{
		Event:      HookPreSearch,
		ToolName:   "search_files",
		FilePath:   validPath,
		Operation:  "search",
		Timestamp:  time.Now(),
		WorkingDir: workingDir,
		Metadata:   map[string]interface{}{"pattern": pattern},
	}
	if _, err := e.hookManager.ExecuteHooks(ctx, HookPreSearch, hookCtx); err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: pre-search hook denied: %v", err), FilenameOnly: true}, nil
	}
	out, err := e.performSmartSearchOutcome(ctx, validPath, pattern, false, opts.FileTypes, opts.NoIgnore, opts.MaxResults, opts.Offset, opts.Include)
	if err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: Search error: %v", err), FilenameOnly: true}, nil
	}
	hookCtx.Event = HookPostSearch
	_, _ = e.hookManager.ExecuteHooks(ctx, HookPostSearch, hookCtx)
	out.FilenameOnly = true
	return out, nil
}

func (e *UltraFastEngine) advancedSearchOutcomeFromOpts(ctx context.Context, opts SearchOptions) (SearchOutcome, error) {
	if err := e.acquireOperation(ctx, "search"); err != nil {
		return SearchOutcome{}, err
	}
	start := time.Now()
	defer e.releaseOperation("search", start)

	path := NormalizePath(opts.Path)
	pattern := opts.Pattern
	outputFormat := opts.OutputFormat
	if outputFormat == "" {
		outputFormat = "auto"
	}
	contextLines := opts.ContextLines
	maxResults := e.searchPageSize(opts.MaxResults)
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}

	if path == "" || pattern == "" {
		return SearchOutcome{Text: "❌ Error: path and pattern are required"}, nil
	}
	validPath, err := e.validatePath(path)
	if err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: %v", err)}, nil
	}
	workingDir, _ := os.Getwd()
	hookCtx := &HookContext{
		Event:      HookPreSearch,
		ToolName:   "search_files",
		FilePath:   validPath,
		Operation:  "advanced_search",
		Timestamp:  time.Now(),
		WorkingDir: workingDir,
		Metadata:   map[string]interface{}{"pattern": pattern, "case_sensitive": opts.CaseSensitive, "whole_word": opts.WholeWord},
	}
	if _, err := e.hookManager.ExecuteHooks(ctx, HookPreSearch, hookCtx); err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: pre-search hook denied: %v", err)}, nil
	}

	matches, hidden, err := e.performAdvancedTextSearch(ctx, validPath, pattern, opts.CaseSensitive, opts.WholeWord, opts.IncludeContext, contextLines, outputFormat, opts.NoIgnore, opts.FileTypes, opts.Include)
	if err != nil {
		return SearchOutcome{Text: fmt.Sprintf("❌ Error: %v", err)}, nil
	}

	SortSearchMatches(matches)
	totalBeforeCap := len(matches)
	page, truncated, next := SliceSearchPage(matches, offset, maxResults)
	reason := ""
	if truncated {
		reason = "max_results"
	}

	hookCtx.Event = HookPostSearch
	hookCtx.Metadata["match_count"] = len(page)
	_, _ = e.hookManager.ExecuteHooks(ctx, HookPostSearch, hookCtx)

	if len(page) == 0 && offset == 0 {
		return SearchOutcome{
			Text:        fmt.Sprintf("🔍 No matches found for pattern '%s' in %s\n0 coincidencias en contenido", pattern, path),
			Matches:     []SearchMatch{},
			MatchCount:  0,
			HiddenCount: hidden.Total(),
			Hidden:      hidden,
			ExactTotal:  true,
		}, nil
	}

	text := e.formatAdvancedSearchOutput(page, pattern, path, outputFormat, opts.IncludeContext, contextLines, totalBeforeCap, maxResults, truncated, offset, next)
	return SearchOutcome{
		Text:        text,
		Matches:     page,
		MatchCount:  totalBeforeCap,
		Truncated:   truncated,
		HiddenCount: hidden.Total(),
		Hidden:      hidden,
		Offset:      offset,
		NextOffset:  next,
		TruncReason: reason,
		ExactTotal:  true,
	}, nil
}

func hitsFromFilenameResults(results []string) []SearchMatch {
	out := make([]SearchMatch, 0, len(results))
	for _, r := range results {
		out = append(out, SearchMatch{File: strings.TrimPrefix(r, "📄 ")})
	}
	return out
}
