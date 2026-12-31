package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mcp/filesystem-ultra/core"
)

// registerGitTools registers the git tool
func registerGitTools(reg *toolRegistry) {
	engine := reg.engine
	gitNetwork := reg.gitNetwork

	gitActions := []string{"status", "diff", "log", "show", "add", "commit", "restore", "branch", "init", "remote", "review", "stash"}
	gitDesc := "git — Git operations: status, diff, review, log, show, add, commit, restore, branch, init, remote, stash. " +
		"push/fetch/pull are absent unless the server was started with --git-network (pull is --ff-only). " +
		"stash is local only. " +
		"status returns the porcelain listing in the text block and, in structuredContent, the repository state (branch, upstream, ahead/behind, change counters) and the changed files (path + porcelain code, e.g. \" M\" modified, \"??\" untracked). " +
		"Must be run from within a git repository. Related: analyze_operation, edit_file, help."
	actionHelp := `git(action:"status")  // or: diff, log, show, add, commit, restore, branch, init, remote, stash`
	if gitNetwork {
		gitActions = []string{"status", "diff", "log", "show", "add", "commit", "push", "fetch", "pull", "restore", "branch", "init", "remote", "review", "stash"}
		gitDesc = "git — Git operations: status, diff, review, log, show, add, commit, push, fetch, pull, restore, branch, init, remote, stash. " +
			"pull is --ff-only (no merge, no rebase). stash identifies entries by commit OID. " +
			"Must be run from within a git repository. Related: analyze_operation, edit_file, help."
		actionHelp = `git(action:"status")  // or: diff, log, show, add, commit, push, fetch, pull, restore, branch, init, remote, stash`
	}

	gitOpts := []mcp.ToolOption{
		mcp.WithTitleAnnotation("Git Version Control"),
		mcp.WithDescription(gitDesc),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true), // restore, branch delete
		mcp.WithIdempotentHintAnnotation(false), // commit, restore, branch delete are not idempotent
		mcp.WithOpenWorldHintAnnotation(gitNetwork),
		mcp.WithString("action", mcp.Required(), mcp.Description("Action: "+strings.Join(gitActions, ", ")), mcp.Enum(gitActions...)),
		mcp.WithString("path", mcp.Description("Working directory or file path (default: auto-detect repo root). If a file path, used as implicit pathspec for diff/log/status.")),
		mcp.WithArray("paths", mcp.WithStringItems(),
			mcp.Description("Pathspec: native array of file/dir paths relative to repo root. Limits diff/log/status/add/restore to these paths. Equivalent to 'git <cmd> -- <paths>'. Rejected for commit: use add(paths) first, then commit without paths.")),
		mcp.WithString("output", mcp.Description("Output format. diff/show: 'stat' (default) | 'name-only' | 'full'. status: 'name-only' | 'full' — in compact mode, status without explicit output returns a one-line summary; pass output explicitly (either value) to get the changed-file listing. status 'full' prepends a readable summary to porcelain v2; max_lines bounds the listing and truncated reports omissions. log: 'oneline' (default) | 'full'.")),
		mcp.WithNumber("max_lines", mcp.Description("Max output lines before truncation with hint footer (default: 200)")),
		mcp.WithNumber("start_line", mcp.Description("First output line to show (1-based). diff/log/show: the lines before it are skipped, so a truncated output can be continued with start_line=<last shown + 1>.")),
		mcp.WithNumber("end_line", mcp.Description("Last output line to show (absolute, inclusive). diff/log/show.")),
		mcp.WithNumber("limit", mcp.Description("log: max commits to return (default: 10)")),
		mcp.WithString("rev", mcp.Description("Revision or range (e.g. 'HEAD~3', 'abc123..def456', 'main'). diff/log/show. show: a blob or tree rev ('HEAD:path') returns the object content once, with no commit header.")),
		mcp.WithString("pickaxe", mcp.Description("log only: git log -S as one argv (\"-S\"+pattern), so a leading '-' is data. Rejects empty, NUL, newline, and more than 512 bytes. Not -G.")),
		mcp.WithBoolean("staged", mcp.Description("diff: compare index vs HEAD (--cached). Default: false.")),
		mcp.WithString("message", mcp.Description("commit: message text (required for commit)")),
		mcp.WithString("name", mcp.Description("branch: branch name to create/switch/delete. push: branch to push (default: current upstream).")),
		mcp.WithString("remote", mcp.Description("push/fetch/remote: remote name (default: 'origin' for push/fetch; omit for remote to list all). Named remotes only — not a URL.")),
		mcp.WithBoolean("checkout", mcp.Description("branch: switch to name (creates with git switch -c if missing). Default: false.")),
		mcp.WithBoolean("delete", mcp.Description("branch: true → delete name (git branch -d). Required to delete; name alone never deletes.")),
		mcp.WithBoolean("force", mcp.Description("branch: with delete:true, true → -D (else -d). push: true → --force-with-lease (never plain --force). Other actions: ignored.")),
		mcp.WithBoolean("prune", mcp.Description("fetch: true → --prune (drop stale remote-tracking refs). Default: false.")),
		mcp.WithBoolean("update", mcp.Description("add: true → git add -u (tracked modifications only; does not stage untracked paths such as .agent/). paths optional.")),
		mcp.WithString("stash_action", mcp.Description("stash: list (default) | show | push | apply | drop | pop. show/apply/drop/pop require rev as a commit OID, not stash@{n}. drop and pop are destructive and require force:true.")),
		mcp.WithBoolean("include_untracked", mcp.Description("stash push: include untracked files (-u). Ignored files stay excluded.")),
		mcp.WithNumber("offset", mcp.Description("review/diff page start (0-based file index). Omit on diff to keep the unpaged stat/full output. review always pages.")),
		mcp.WithString("expected_status_hash", mcp.Description("review/diff: status_hash from the previous page. Mismatch returns STALE_GIT and no diff body.")),
	}
	gitTool := mcp.NewTool("git", gitOpts...)

	reg.addTool(gitTool, auditWrap(engine, "git", func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := request.Params.Arguments.(map[string]interface{})

		action, _ := args["action"].(string)
		path, _ := args["path"].(string)

		if action == "" {
			return usageError(
				"missing 'action' parameter",
				actionHelp), nil
		}
		if engine.PolicyEnabled() {
			return policyResult(core.GitPolicyBlock()), nil
		}

		// Normalize path
		if path != "" {
			path = core.NormalizePath(path)
		}

		// Dispatch without repo check for init action
		if action == "init" {
			return gitInit(ctx, engine, path, args)
		}

		// For all other actions, detect git repo
		repoRoot, err := core.FindGitRoot(path)
		if err != nil {
			return usageError(
				fmt.Sprintf("path is not inside a git repository: %s", path),
				`git(action:"init", path:"C:/path/to/repo")  // to create one`), nil
		}

		// Check access control
		if !engine.IsPathAllowed(repoRoot) {
			return notAllowedResult(engine, repoRoot), nil
		}

		// Repository-level safety, as mcp-server-git v2.5.0 runs when it
		// opens a repository: refuse an index that names a path outside
		// the working tree, a promisor remote on a git too old to honor
		// GIT_NO_LAZY_FETCH, and a checked-out submodule on a git older
		// than 2.33.
		if err := gitRepoSafetyCheck(ctx, repoRoot); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		if _, hasPaths := args["paths"]; !hasPaths {
			switch action {
			case "status", "diff", "log":
				if pathspec, ok := implicitGitPathspec(path, repoRoot); ok {
					args["paths"] = []interface{}{pathspec}
				}
			}
		}

		// Option-injection guard runs BEFORE the destructive gate so an
		// option-like value (leading '-') is rejected coherently regardless of
		// force/gate state, rather than depending on each handler checking it
		// after the gate. Applies to every user-supplied value that reaches git
		// as a positional argument.
		for _, f := range []string{"rev", "name", "remote"} {
			if v, _ := args[f].(string); v != "" {
				if errRes := rejectOptionLike(f, v); errRes != nil {
					return errRes, nil
				}
			}
		}
		// pickaxe is not option-like: it is concatenated onto -S so a leading
		// '-' stays data. Do not run rejectOptionLike on it. rev/name/remote stay strict.
		if _, ok := args["pickaxe"]; ok && action != "log" {
			return mcp.NewToolResultError(`pickaxe is only valid for action:"log"`), nil
		}

		// Anti-destructive protection for dangerous git operations
		if isDestructiveGitAction(action, args) && !getBoolArg(args, "force") {
			return usageError(
				fmt.Sprintf("destructive git operation '%s' requires force:true for safety", action),
				fmt.Sprintf(`git(action:"%s", paths:["file.txt"], force:true)`, action)), nil
		}

		switch action {
		case "status":
			return gitStatus(ctx, engine, repoRoot, args)
		case "diff":
			return gitDiff(ctx, engine, repoRoot, args)
		case "log":
			return gitLog(ctx, engine, repoRoot, args)
		case "show":
			return gitShow(ctx, engine, repoRoot, args)
		case "add":
			return gitAdd(ctx, engine, repoRoot, args)
		case "commit":
			return gitCommit(ctx, engine, repoRoot, args)
		case "push":
			if !gitNetwork {
				return usageError("git push requires --git-network", `restart the server with --git-network`), nil
			}
			return gitPush(ctx, engine, repoRoot, args)
		case "fetch":
			if !gitNetwork {
				return usageError("git fetch requires --git-network", `restart the server with --git-network`), nil
			}
			return gitFetch(ctx, engine, repoRoot, args)
		case "pull":
			if !gitNetwork {
				return usageError("git pull requires --git-network", `restart the server with --git-network`), nil
			}
			return gitPull(ctx, engine, repoRoot, args)
		case "stash":
			return gitStash(ctx, engine, repoRoot, args)
		case "restore":
			return gitRestore(ctx, engine, repoRoot, args)
		case "branch":
			return gitBranch(ctx, engine, repoRoot, args)
		case "remote":
			return gitRemote(ctx, engine, repoRoot, args)
		case "review":
			return gitReview(ctx, engine, repoRoot, args)
		default:
			return usageError(
				fmt.Sprintf("unknown action %q", action),
				actionHelp), nil
		}
	}), gitHelpExamples(gitNetwork)...)
}

func gitHelpExamples(gitNetwork bool) []string {
	ex := []string{
		`git(action:"status")`,
		`git(action:"diff", paths:["lib/dPeticiones.php"], output:"stat")`,
		`git(action:"log", limit:5, paths:["public_html/ajax/"])`,
		`git(action:"log", pickaxe:"IntroducedString")`,
		`git(action:"show", rev:"HEAD", output:"full")`,
		`git(action:"add", paths:["src/file.php"])`,
		`git(action:"commit", message:"fix: short description")`,
	}
	if gitNetwork {
		ex = append(ex,
			`git(action:"push")`,
			`git(action:"push", name:"feature/new")`,
			`git(action:"fetch", prune:true)`,
			`git(action:"pull")`,
		)
	}
	return append(ex,
		`git(action:"stash", stash_action:"push", message:"wip")`,
		`git(action:"stash", stash_action:"apply", rev:"abc1234")`,
		`git(action:"remote")`,
		`git(action:"restore", paths:["file.txt"], staged:true)`,
		`git(action:"review")`,
		`git(action:"branch", name:"feature/new", checkout:true)`,
		`git(action:"branch", name:"old", delete:true)`,
	)
}

// gitInit initializes a new git repository
func gitInit(ctx context.Context, engine *core.UltraFastEngine, path string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	targetPath := path
	if targetPath == "" {
		targetPath = "."
	}
	targetPath = core.NormalizePath(targetPath)

	if !engine.IsPathAllowed(targetPath) {
		return notAllowedResult(engine, targetPath), nil
	}

	// githooks for init - use pre-create hook context
	hookCtx := &core.HookContext{
		Event:     core.HookPreCreate,
		ToolName:  "git",
		FilePath:  targetPath,
		Operation: "init",
		Metadata:  map[string]interface{}{"git_operation": "init"},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreCreate, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git init denied by hook: %v", err)), nil
	}

	output, err := execGitCommandCtx(ctx, targetPath, "git", "init")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git init failed: %v\n%s", err, output)), nil
	}

	hookCtx.Event = core.HookPostCreate
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostCreate, hookCtx)

	if engine.IsCompactMode() {
		return mcp.NewToolResultText("OK: repository initialized"), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Initialized empty Git repository in %s\n%s", targetPath, output)), nil
}

// gitStatus returns the current git status.
//
// output:
//   - "name-only" (default) → porcelain v1 with branch line (`-b`)
//   - "full"                → porcelain v1 with branch line AND branch tracking info (porcelain=v2 -b)
//
// paths: optional native array; appended after `--` to limit the scope.
//
// Compact mode: with no explicit `output` the response is the one-line summary
// ("repo (branch) | +1 ~2 ?3 | dirty"). An explicitly passed `output` (even the
// default value "name-only") opts out of the summary and returns the file
// listing — this is the escape hatch when the agent needs to know WHICH files
// changed, not just how many.
func gitStatus(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	output, _ := parseOutputArg(args, "output", "name-only", []string{"name-only", "full"})
	// parseOutputArg never errors with a valid default, but defensive:
	if output == "" {
		output = "name-only"
	}
	// Was `output` explicitly passed? In compact mode that opts out of the
	// one-line summary and returns the porcelain file listing instead.
	_, outputExplicit := args["output"].(string)
	maxLines := parseIntArg(args, "max_lines", 200)

	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}

	// The porcelain v1 form is always read: it feeds the structured
	// payload and the one-line summary, whatever `output` asks for.
	v1Args := []string{"status", "--porcelain=v1", "-b"}
	v1Args = append(v1Args, gitStatusPathspec(paths)...)

	v1Output, werr := execGitCommandCtx(ctx, repoRoot, "git", v1Args...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git status failed: %v\n%s", werr, v1Output)), nil
	}

	var text string
	switch {
	case engine.IsCompactMode() && !outputExplicit:
		text = gitStatusSummaryLine(repoRoot, v1Output)
	case output == "full":
		v2Args := []string{"status", "--porcelain=v2", "-b"}
		v2Args = append(v2Args, gitStatusPathspec(paths)...)
		v2Output, verr := execGitCommandCtx(ctx, repoRoot, "git", v2Args...)
		if verr != nil {
			return mcp.NewToolResultError(fmt.Sprintf("git status failed: %v\n%s", verr, v2Output)), nil
		}
		// Prepend a readable summary, then apply the same output bound
		// as the v1 listing below.
		text = gitStatusSummaryLine(repoRoot, v1Output) + "\n" + strings.TrimRight(v2Output, "\n")
	default:
		text = v1Output
	}

	boundedText := truncateOutput(text, maxLines)
	payload := gitStatusPayloadLimit(repoRoot, v1Output, maxLines)
	payload["truncated"] = boundedText != text
	if boundedText != text {
		payload["continuation"] = "Narrow paths or raise max_lines to retrieve the omitted status lines."
	}
	return mcp.NewToolResultStructured(payload, boundedText), nil
}

// gitStatusPathspec appends the pathspec separator and the paths to a git
// command, so status/diff/log only report the requested scope.
func gitStatusPathspec(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := []string{"--"}
	for _, p := range paths {
		out = append(out, core.NormalizePath(p))
	}
	return out
}

// gitStatusPayload is the structured view of a git status: branch, upstream,
// ahead/behind, the change counters and the changed files.
//
// The file list is part of the payload because a client that renders
// structuredContent (and ignores the text block) otherwise sees only the
// counters and cannot learn WHICH files changed — the porcelain listing in the
// text block is invisible to it. The counters still describe the whole
// requested scope, even when the list itself is bounded.
//
// Each entry carries the path and the porcelain v1 code of its line (" M"
// modified in the worktree, "M " modified and staged, "??" untracked, "A "
// added, "D " deleted, "R " renamed, "UU" conflicted). The code is kept
// instead of a normalized word because it is the shortest form that tells
// the index state and the worktree state apart.
func gitStatusPayload(repoRoot, porcelain string) map[string]any {
	return gitStatusPayloadLimit(repoRoot, porcelain, 0)
}

// gitStatusPayloadLimit is gitStatusPayload with a bound on the number of
// files in the payload (0 = no bound). The omitted files are reported in
// files_omitted.
func gitStatusPayloadLimit(repoRoot, porcelain string, maxFiles int) map[string]any {
	branch, upstream, ahead, behind := parseGitBranchLine(porcelain)
	staged, unstaged, untracked, conflicts, files := 0, 0, 0, 0, 0
	entries := make([]map[string]any, 0, 16)
	for _, line := range strings.Split(porcelain, "\n") {
		if line == "" || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ") {
			continue
		}
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		if code == "!!" {
			continue
		}
		switch code {
		case "??":
			untracked++
		default:
			switch code {
			case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
				conflicts++
			}
			if code[0] != ' ' && code[0] != '?' {
				staged++
			}
			if code[1] != ' ' && code[1] != '?' {
				unstaged++
			}
		}
		files++
		if maxFiles <= 0 || len(entries) < maxFiles {
			entries = append(entries, map[string]any{
				"path": gitStatusPath(line),
				"code": code,
			})
		}
	}
	payload := map[string]any{
		"action":     "status",
		"branch":     branch,
		"upstream":   upstream,
		"ahead":      ahead,
		"behind":     behind,
		"staged":     staged,
		"unstaged":   unstaged,
		"untracked":  untracked,
		"conflicts":  conflicts,
		"file_count": files,
		"files":      entries,
		"truncated":  false,
		"summary":    gitStatusSummaryLine(repoRoot, porcelain),
	}
	if omitted := files - len(entries); omitted > 0 {
		payload["files_omitted"] = omitted
	}
	return payload
}

// gitStatusPath returns the path of a porcelain v1 line. A rename is written
// as "old -> new"; the new name is the one the agent cares about.
func gitStatusPath(line string) string {
	path := line[3:]
	if i := strings.Index(path, " -> "); i >= 0 {
		path = path[i+4:]
	}
	return path
}

// parseGitBranchLine reads the porcelain v1 branch line
// ("## main...origin/main [ahead 1, behind 2]") and returns the branch, its
// upstream and the ahead/behind counters.
func parseGitBranchLine(porcelain string) (branch, upstream string, ahead, behind int) {
	for _, line := range strings.Split(porcelain, "\n") {
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		state := strings.TrimSpace(strings.TrimPrefix(line, "## "))
		switch {
		case strings.HasPrefix(state, "No commits yet on "):
			return strings.TrimPrefix(state, "No commits yet on "), "", 0, 0
		case strings.HasPrefix(state, "Initial commit on "):
			return strings.TrimPrefix(state, "Initial commit on "), "", 0, 0
		}
		name := state
		if i := strings.Index(state, "..."); i > 0 {
			name = state[:i]
			rest := state[i+3:]
			if j := strings.Index(rest, " ["); j >= 0 {
				rest = rest[:j]
			}
			upstream = strings.TrimSpace(rest)
		}
		if i := strings.Index(state, "["); i >= 0 {
			inner := state[i+1:]
			if j := strings.Index(inner, "]"); j >= 0 {
				inner = inner[:j]
			}
			for _, part := range strings.Split(inner, ",") {
				part = strings.TrimSpace(part)
				switch {
				case strings.HasPrefix(part, "ahead "):
					ahead, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "ahead ")))
				case strings.HasPrefix(part, "behind "):
					behind, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind ")))
				}
			}
		}
		return strings.TrimSpace(name), upstream, ahead, behind
	}
	return "", "", 0, 0
}

// gitStatusCompact returns a compact one-line status summary
func gitStatusCompact(repoRoot, output string) (*mcp.CallToolResult, error) {
	return mcp.NewToolResultText(gitStatusSummaryLine(repoRoot, output)), nil
}

// gitStatusSummaryLine is the one-line status summary:
// "repo (branch) | +staged ~unstaged ?untracked | clean|dirty".
func gitStatusSummaryLine(repoRoot, output string) string {
	lines := strings.Split(output, "\n")

	currentBranch, upstream := "", ""
	stagedCount, unstagedCount, untrackedCount := 0, 0, 0

	for _, line := range lines {
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "## "):
			branchState := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			switch {
			case strings.HasPrefix(branchState, "No commits yet on "):
				currentBranch = strings.TrimPrefix(branchState, "No commits yet on ")
			case strings.HasPrefix(branchState, "Initial commit on "):
				currentBranch = strings.TrimPrefix(branchState, "Initial commit on ")
			default:
				fields := strings.Fields(branchState)
				if len(fields) > 0 {
					currentBranch = fields[0]
				}
			}
			continue
		case strings.HasPrefix(line, "# branch.head "):
			currentBranch = strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			continue
		case strings.HasPrefix(line, "# branch.upstream "):
			upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
			continue
		case strings.HasPrefix(line, "# "):
			continue
		case strings.HasPrefix(line, "? "):
			untrackedCount++
			continue
		case strings.HasPrefix(line, "! "):
			continue
		case len(line) >= 4 && line[1] == ' ' && (line[0] == '1' || line[0] == '2' || line[0] == 'u'):
			fields := strings.Fields(line)
			if len(fields) > 1 && len(fields[1]) >= 2 {
				if fields[1][0] != '.' {
					stagedCount++
				}
				if fields[1][1] != '.' {
					unstagedCount++
				}
			}
			continue
		}

		if len(line) < 2 {
			continue
		}
		staged, unstaged := line[0], line[1]
		if staged == '?' && unstaged == '?' {
			untrackedCount++
			continue
		}
		if staged != ' ' {
			stagedCount++
		}
		if unstaged != ' ' {
			unstagedCount++
		}
	}

	if currentBranch != "" && upstream != "" {
		currentBranch += "..." + upstream
	}

	repoName := repoRoot
	if idx := strings.LastIndex(repoRoot, "/"); idx != -1 {
		repoName = repoRoot[idx+1:]
	}
	if runtime.GOOS == "windows" {
		if idx := strings.LastIndex(repoRoot, "\\"); idx != -1 {
			repoName = repoRoot[idx+1:]
		}
	}

	status := "clean"
	if stagedCount+unstagedCount+untrackedCount > 0 {
		status = "dirty"
	}

	return fmt.Sprintf("%s (%s) | +%d ~%d ?%d | %s",
		repoName, currentBranch, stagedCount, unstagedCount, untrackedCount, status)
}

// diffGuardrailThreshold is the file-count above which output:"full" without
// paths is downgraded to stat with a banner. See upgrade plan §B guardrail L2.
const diffGuardrailThreshold = 20

// gitDiff returns the diff output with the 4-layer guardrail from docs/git-tool-spec.md §3.
//
// Layer 1 — default output = "stat".
// Layer 2 — output=="full" && len(paths)==0 && changedFiles > diffGuardrailThreshold
//
//	→ downgrade to stat, prepend banner (no error, just degrade).
//
// Layer 3 — output=="full" with explicit paths → honor the request.
// Layer 4 — max_lines (default 200) applies to ALL output, with footer if truncated.
func gitDiff(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	staged, _ := args["staged"].(bool)
	rev, _ := args["rev"].(string)
	if rev != "" {
		if errRes := rejectOptionLike("rev", rev); errRes != nil {
			return errRes, nil
		}
	}

	out, errRes := parseOutputArg(args, "output", "stat", []string{"stat", "name-only", "full"})
	if errRes != nil {
		return errRes, nil
	}

	maxLines := parseIntArg(args, "max_lines", 200)
	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}
	if _, page := args["offset"]; page || strings.TrimSpace(stringArg(args, "expected_status_hash")) != "" {
		return gitDiffPage(ctx, engine, repoRoot, args, staged, rev, out, maxLines, paths)
	}

	// ---- Layer 2 guardrail: count first, downgrade if too many files ----
	banner := ""
	if out == "full" && len(paths) == 0 {
		count, cerr := countChangedFiles(ctx, repoRoot, rev, staged)
		if cerr == nil && count > diffGuardrailThreshold {
			out = "stat"
			banner = fmt.Sprintf(
				"[GUARDARRAIL: %d archivos modificados sin 'paths' — mostrando stat. Pide output:\"full\" con paths:[\"archivo\"] para diff concreto.]\n",
				count)
		}
	}

	// ---- Build git command ----
	cmdArgs := []string{"diff", "--no-ext-diff"}
	if staged {
		cmdArgs = append(cmdArgs, "--cached")
	}
	if rev != "" {
		cmdArgs = append(cmdArgs, rev)
	}
	switch out {
	case "stat":
		cmdArgs = append(cmdArgs, "--stat")
	case "name-only":
		cmdArgs = append(cmdArgs, "--name-only")
		// "full" → no extra flag, plain patch
	}
	if len(paths) > 0 {
		cmdArgs = append(cmdArgs, "--")
		for _, p := range paths {
			cmdArgs = append(cmdArgs, core.NormalizePath(p))
		}
	}

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git diff failed: %v\n%s", werr, output)), nil
	}

	if strings.TrimSpace(output) == "" {
		// Friendly "no changes" message based on what was asked
		switch {
		case rev != "":
			return mcp.NewToolResultText("No changes in range " + rev), nil
		case staged:
			return mcp.NewToolResultText("No staged changes"), nil
		default:
			return mcp.NewToolResultText("No unstaged changes"), nil
		}
	}

	// Compact mode of the SERVER caps differently, but the spec's max_lines always wins
	// for LLM consumers. We apply max_lines unconditionally and prepend the banner if downgraded.
	final := banner + gitOutputWindow(output, args, maxLines)

	// Server compact mode still trims further if it's an extreme case (>10k chars).
	if engine.IsCompactMode() && len(final) > 10000 {
		final = final[:10000] + "\n... (truncated by compact mode)"
	}

	return mcp.NewToolResultText(final), nil
}

// gitLog returns the commit log.
//
// output: "oneline" (default) | "full"
// limit:  default 10
// rev:    optional single rev or range
// paths:  optional pathspec array
func gitLog(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	rev, _ := args["rev"].(string)
	if rev != "" {
		if errRes := rejectOptionLike("rev", rev); errRes != nil {
			return errRes, nil
		}
	}
	pickaxe := ""
	if raw, ok := args["pickaxe"]; ok {
		s, ok := raw.(string)
		if !ok {
			return mcp.NewToolResultError("invalid pickaxe: expected string"), nil
		}
		if errRes := validatePickaxe(s); errRes != nil {
			return errRes, nil
		}
		pickaxe = s
	}

	out, errRes := parseOutputArg(args, "output", "oneline", []string{"oneline", "full"})
	if errRes != nil {
		return errRes, nil
	}

	limit := parseIntArg(args, "limit", 10)
	maxLines := parseIntArg(args, "max_lines", 200)
	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}

	cmdArgs := []string{"log", fmt.Sprintf("-%d", limit)}
	if out == "oneline" {
		cmdArgs = append(cmdArgs, "--oneline", "--decorate")
	} else {
		// full: hash + subject + author + date relative
		cmdArgs = append(cmdArgs, "--format=%H|%s|%an|%ad", "--date=relative")
	}
	if pickaxe != "" {
		// One argv. A pattern that starts with "-" is data, not an option.
		cmdArgs = append(cmdArgs, "-S"+pickaxe)
	}
	if rev != "" {
		cmdArgs = append(cmdArgs, rev)
	}
	if len(paths) > 0 {
		cmdArgs = append(cmdArgs, "--")
		for _, p := range paths {
			cmdArgs = append(cmdArgs, core.NormalizePath(p))
		}
	}

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git log failed: %v\n%s", werr, output)), nil
	}

	if strings.TrimSpace(output) == "" {
		return mcp.NewToolResultText("No commits yet"), nil
	}

	// Apply max_lines truncation unconditionally; this is the LLM-consumer contract.
	return mcp.NewToolResultText(gitOutputWindow(output, args, maxLines)), nil
}

// gitShow displays a commit: stat by default, full/Name-only on demand.
// rev is required; paths optionally scopes the diff shown.
//
// The response is split into header (commit metadata + message) and body
// (stat / name-only / patch). max_lines applies ONLY to the body: the header
// is always shown in full (defensively capped at showHeaderMaxLines) so a long
// commit message can no longer eat the diff budget before the patch starts.
//
// A rev can also point at a TREE or a BLOB ("HEAD:path"). Those objects have
// no commit message, so there is no header to show: `git show --no-patch` on a
// blob prints the file content itself. Treating that content as the header
// duplicated the whole body and labelled it "[commit message truncated: ...]".
// The object type is probed with `git cat-file -t` so the header phase is
// skipped for trees and blobs (see gitObjectType).
func gitShow(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	rev, _ := args["rev"].(string)
	if rev == "" {
		return usageError(
			"missing 'rev' parameter (required for show)",
			`git(action:"show", rev:"HEAD")`), nil
	}
	if errRes := rejectOptionLike("rev", rev); errRes != nil {
		return errRes, nil
	}

	out, errRes := parseOutputArg(args, "output", "stat", []string{"stat", "name-only", "full"})
	if errRes != nil {
		return errRes, nil
	}

	maxLines := parseIntArg(args, "max_lines", 200)
	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}

	// ---- Object type probe: only commits and tags carry a header ----
	// A rev range ("HEAD~1..HEAD") is not an object and fails the probe, so
	// it keeps the commit flow — a range really does have commit messages.
	objType := gitObjectType(ctx, repoRoot, rev)
	hasHeader := objType != "blob" && objType != "tree"

	// ---- Header: commit metadata + message, never counted against max_lines ----
	header := ""
	if hasHeader {
		var herr error
		header, herr = execGitCommandCtx(ctx, repoRoot, "git", "show", "--no-patch", rev)
		if herr != nil {
			return mcp.NewToolResultError(fmt.Sprintf("git show failed: %v\n%s", herr, header)), nil
		}
		header = truncateHeader(strings.TrimRight(header, "\n"))
	}

	// ---- Body: stat / name-only / patch, truncated to max_lines ----
	// --format= suppresses the commit message so it does not appear twice.
	cmdArgs := []string{"show", "--no-ext-diff", "--format=", rev}
	if hasHeader {
		// --stat / --name-only describe a commit diff. They are meaningless
		// for a tree or a blob, where the body IS the object content.
		switch out {
		case "stat":
			cmdArgs = append(cmdArgs, "--stat")
		case "name-only":
			cmdArgs = append(cmdArgs, "--name-only")
			// "full" → plain patch
		}
	}
	if len(paths) > 0 {
		cmdArgs = append(cmdArgs, "--")
		for _, p := range paths {
			cmdArgs = append(cmdArgs, core.NormalizePath(p))
		}
	}

	body, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git show failed: %v\n%s", werr, body)), nil
	}
	body = strings.TrimLeft(body, "\n")

	if strings.TrimSpace(body) == "" {
		if hasHeader {
			return mcp.NewToolResultText(header), nil
		}
		return mcp.NewToolResultText(""), nil
	}
	if !hasHeader {
		// Tree / blob: the body is the answer. No header, no duplication.
		return mcp.NewToolResultText(gitOutputWindow(body, args, maxLines)), nil
	}
	return mcp.NewToolResultText(header + "\n\n" + gitOutputWindow(body, args, maxLines)), nil
}

// gitObjectType returns the git object type a rev points at ("blob", "tree",
// "commit", "tag", ...) or "" when the rev is not a single object — a range
// ("HEAD~1..HEAD"), an unknown revision, or a repository without objects.
//
// It is the only reliable way to tell a commit rev (which has a header) from
// a tree or blob rev ("HEAD:path", which does not): the presence of ":" in
// the rev is not enough, because a range can also contain one.
//
// The probe is failure-tolerant on purpose. An empty result means "unknown",
// and the caller keeps the commit flow, which is the safe default for a
// revision that cannot be resolved.
func gitObjectType(ctx context.Context, repoRoot, rev string) string {
	out, err := execGitCommandCtx(ctx, repoRoot, "git", "cat-file", "-t", rev)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// showHeaderMaxLines caps the commit-message header of `git show` so a
// pathological message cannot blow up the response. Normal messages (<40
// lines) are unaffected.
const showHeaderMaxLines = 40

// truncateHeader caps the header at showHeaderMaxLines lines.
func truncateHeader(header string) string {
	lines := strings.Split(header, "\n")
	if len(lines) <= showHeaderMaxLines {
		return header
	}
	return strings.Join(lines[:showHeaderMaxLines], "\n") +
		fmt.Sprintf("\n[commit message truncated: %d lines total, showing %d]", len(lines), showHeaderMaxLines)
}

// gitAdd stages files
// Scope resolution (priority order, no silent fallbacks):
//  1. paths (native array) — stage exactly those files
//  2. none of the above    — explicit error, NEVER default to -A
func gitAdd(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}

	update := getBoolArg(args, "update")
	if len(paths) == 0 && !update {
		return usageError(
			"git add requires explicit 'paths' or update:true (git add -u, tracked files only)",
			`git(action:"add", update:true) or git(action:"add", paths:["src/file.php"])`), nil
	}

	// Normalize. "--" separator is REQUIRED: without it a path like "-A" or
	// "--pathspec-from-file=/etc/passwd" would be parsed by git as an option.
	normalized := make([]string, len(paths))
	for i, p := range paths {
		normalized[i] = core.NormalizePath(p)
	}

	// Pre-write hook
	hookCtx := &core.HookContext{
		Event:     core.HookPreWrite,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "add",
		Metadata:  map[string]interface{}{"git_operation": "add"},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreWrite, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git add denied by hook: %v", err)), nil
	}

	cmdArgs := []string{"add"}
	if update {
		cmdArgs = append(cmdArgs, "-u")
	}
	if len(normalized) > 0 {
		cmdArgs = append(cmdArgs, "--")
		cmdArgs = append(cmdArgs, normalized...)
	}
	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git add failed: %v\n%s", werr, output)), nil
	}

	hookCtx.Event = core.HookPostWrite
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostWrite, hookCtx)

	// git add is silent on success. Always report how many files are now staged
	// so the agent sees the effect without a follow-up status.
	statusOut, _ := execGitCommandCtx(ctx, repoRoot, "git", "status", "--porcelain")
	staged := 0
	var stagedNames []string
	for _, line := range strings.Split(statusOut, "\n") {
		if len(line) > 1 && line[0] != '?' && line[0] != ' ' {
			staged++
			if len(stagedNames) < 8 {
				stagedNames = append(stagedNames, strings.TrimSpace(line[3:]))
			}
		}
	}
	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: staged %d file(s)", staged)), nil
	}
	msg := fmt.Sprintf("Staged %d file(s)", staged)
	if len(stagedNames) > 0 {
		msg += ": " + strings.Join(stagedNames, ", ")
		if staged > len(stagedNames) {
			msg += fmt.Sprintf(" (+%d more)", staged-len(stagedNames))
		}
	}
	if output != "" {
		msg += "\n" + output
	}
	return mcp.NewToolResultText(msg), nil
}

// gitCommit commits staged changes
//
// message: required (string)
// paths is rejected: stage selected paths with add before committing.
// When nothing is staged → usageError with the add example.
func gitCommit(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	if _, supplied := args["paths"]; supplied {
		return validationResult("paths is not supported for commit; use git action:add with paths, then commit the staged changes", "paths", "omit paths for commit"), nil
	}
	message, _ := args["message"].(string)
	if message == "" {
		return usageError(
			"missing 'message' parameter (required for commit)",
			`git(action:"commit", message:"fix: short description")`), nil
	}

	// Pre-write hook — can deny commit
	hookCtx := &core.HookContext{
		Event:     core.HookPreWrite,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "commit",
		Metadata:  map[string]interface{}{"git_operation": "commit"},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreWrite, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git commit denied by hook: %v", err)), nil
	}

	// Get staged diff --stat for risk assessment
	stagedStat, werr := execGitCommandCtx(ctx, repoRoot, "git", "diff", "--cached", "--shortstat")
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git commit failed: %v", werr)), nil
	}

	if strings.TrimSpace(stagedStat) == "" {
		return usageError(
			"nothing staged to commit",
			`git(action:"add", paths:["file.txt"])`), nil
	}

	// Risk assessment
	stagedFiles, stagedInsertions, stagedDeletions := parseShortStat(stagedStat)
	riskLevel := "LOW"
	if stagedFiles > 15 || stagedInsertions > 800 {
		riskLevel = "MEDIUM"
	}
	if stagedFiles > 40 || stagedInsertions > 3000 || stagedDeletions > 500 {
		riskLevel = "HIGH"
	}

	hookCtx.Content = message
	hookCtx.Metadata["risk"] = riskLevel
	hookCtx.Metadata["staged_files"] = stagedFiles
	hookCtx.Metadata["staged_insertions"] = stagedInsertions

	cmdArgs := append(gitIdentityArgs(ctx, repoRoot), "commit", "-m", message)

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git commit failed: %v\n%s", werr, output)), nil
	}

	hookCtx.Event = core.HookPostWrite
	hookCtx.Metadata["commit_hash"] = extractCommitHash(output)
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostWrite, hookCtx)

	commitHash, _ := execGitCommandCtx(ctx, repoRoot, "git", "rev-parse", "--short", "HEAD")

	if engine.IsCompactMode() {
		lines := strings.Split(strings.TrimSpace(output), "\n")
		if len(lines) > 0 {
			commitInfo := lines[0]
			rest := ""
			if len(lines) > 1 && strings.Contains(lines[1], "file") {
				rest = " " + strings.TrimSpace(lines[1])
			}
			return mcp.NewToolResultText(commitInfo + rest + fmt.Sprintf(" | risk:%s", riskLevel)), nil
		}
		return mcp.NewToolResultText(output), nil
	}

	summary := fmt.Sprintf("✅ Commit: %s\nMessage: %s\nFiles: %d | +%d -%d\nRisk: %s",
		strings.TrimSpace(commitHash), message, stagedFiles, stagedInsertions, stagedDeletions, riskLevel)
	return mcp.NewToolResultText(summary), nil
}

// The three counters of a `git diff --shortstat` line are matched by pattern,
// not by field position: git writes " 3 files changed, 93 insertions(+), 18
// deletions(-)", so the insertions token carries the comma that separates it
// from the deletions part and the files token is followed by "changed,". A
// positional parse therefore sees the insertions count only when the line has
// no deletions part at all, and reported "+0 -18" for every mixed change.
var (
	shortStatFilesRe = regexp.MustCompile(`(\d+)\s+files?\s+changed`)
	shortStatInsRe   = regexp.MustCompile(`(\d+)\s+insertions?\(\+\)`)
	shortStatDelRe   = regexp.MustCompile(`(\d+)\s+deletions?\(-\)`)
)

// parseShortStat parses "N files changed, M insertions(+), D deletions(-)" from git diff --shortstat.
// Returns zeros on empty or unparseable input. Handles singular/plural and optional parts.
func parseShortStat(shortstat string) (files, insertions, deletions int) {
	shortstat = strings.TrimSpace(shortstat)
	if shortstat == "" {
		return 0, 0, 0
	}
	return shortStatCount(shortStatFilesRe, shortstat),
		shortStatCount(shortStatInsRe, shortstat),
		shortStatCount(shortStatDelRe, shortstat)
}

// shortStatCount returns the first captured number of re in s, or 0.
func shortStatCount(re *regexp.Regexp, s string) int {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// gitRestore restores files from index or a specific commit.

// gitRestore restores files from index or a specific commit.
//
// params (per docs/git-tool-spec.md §1):
//   - paths  native array, REQUIRED (refuse to default to whole tree)
//   - staged bool: --staged variant (non-destructive, unstage-only)
//   - rev    string: --source=<rev> variant
//
// Spec §2 row 'restore': no implicit whole-tree restore. Must pass `paths`.
// `isDestructiveGitAction` exempts `staged:true` from the force gate.
func gitRestore(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	staged, _ := args["staged"].(bool)
	rev, _ := args["rev"].(string)
	if rev != "" {
		if errRes := rejectOptionLike("rev", rev); errRes != nil {
			return errRes, nil
		}
	}

	paths, errRes := pathsFromArgs(args)
	if errRes != nil {
		return errRes, nil
	}
	if len(paths) == 0 {
		return usageError(
			"git restore requires explicit 'paths' (no implicit whole-tree restore)",
			`git(action:"restore", paths:["file.txt"])`), nil
	}
	for i := range paths {
		paths[i] = core.NormalizePath(paths[i])
	}

	// Pre-delete hook (destructive to working tree when not --staged)
	hookCtx := &core.HookContext{
		Event:     core.HookPreDelete,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "restore",
		Metadata:  map[string]interface{}{"git_operation": "restore", "staged": staged, "rev": rev},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreDelete, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git restore denied by hook: %v", err)), nil
	}

	// Build command. Subcommand "restore" ALWAYS first; `rev` (when present)
	// must be passed as `--source=<rev>` (positional is parsed as a pathspec).
	cmdArgs := []string{"restore"}
	if staged {
		cmdArgs = append(cmdArgs, "--staged")
	}
	if rev != "" {
		cmdArgs = append(cmdArgs, "--source="+rev)
	}
	cmdArgs = append(cmdArgs, "--")
	cmdArgs = append(cmdArgs, paths...)

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git restore failed: %v\n%s", werr, output)), nil
	}

	hookCtx.Event = core.HookPostDelete
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostDelete, hookCtx)

	scope := fmt.Sprintf("%d file(s)", len(paths))
	src := ""
	if rev != "" {
		src = " from " + rev
	}
	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: restored %s%s", scope, src)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Restored %s%s\n%s", scope, src, output)), nil
}

// extractCommitHash extracts the commit hash from git commit output
func extractCommitHash(output string) string {
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		if strings.Contains(line, "]") && strings.Contains(line, "files changed") {
			// Format: "[main abc1234] commit message"
			parts := strings.Fields(line)
			for i, p := range parts {
				if strings.HasPrefix(p, "[") && i+1 < len(parts) {
					return parts[i+1]
				}
			}
		}
	}
	return ""
}

// gitBranch: list (default), create, switch, or delete.
//
// params:
//   - name     branch name; absence → list mode
//   - checkout bool; switch to name (git switch -c if missing)
//   - delete   bool; required to delete — name alone never deletes
//   - force    bool; with delete:true, escalates -d → -D
func gitBranch(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	name, _ := args["name"].(string)
	if name != "" {
		if errRes := rejectOptionLike("name", name); errRes != nil {
			return errRes, nil
		}
	}
	checkout := getBoolArg(args, "checkout")
	force := getBoolArg(args, "force")
	del := getBoolArg(args, "delete")

	if name == "" {
		if del {
			return usageError(
				"branch delete requires name",
				`git(action:"branch", name:"feature/old", delete:true)`), nil
		}
		output, werr := execGitCommandCtx(ctx, repoRoot, "git", "branch", "-a")
		if werr != nil {
			return mcp.NewToolResultError(fmt.Sprintf("git branch failed: %v\n%s", werr, output)), nil
		}
		if engine.IsCompactMode() {
			lines := strings.Split(output, "\n")
			var result []string
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line != "" {
					result = append(result, line)
				}
			}
			return mcp.NewToolResultText(strings.Join(result, "\n")), nil
		}
		return mcp.NewToolResultText(output), nil
	}

	if del && checkout {
		return usageError(
			"cannot combine delete and checkout",
			`git(action:"branch", name:"feature/old", delete:true)`), nil
	}

	_, existsErr := execGitCommandCtx(ctx, repoRoot, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+name)
	branchExists := existsErr == nil

	if del {
		if !branchExists {
			return usageError(
				fmt.Sprintf("branch %q does not exist", name),
				`git(action:"branch")  // list branches`), nil
		}
		return gitBranchDelete(ctx, engine, repoRoot, name, force)
	}

	if branchExists {
		if checkout {
			return gitBranchSwitch(ctx, engine, repoRoot, name)
		}
		return usageError(
			fmt.Sprintf("branch %q already exists", name),
			`git(action:"branch", name:"feature/old", checkout:true)  // switch; delete:true to delete (-d); delete:true force:true for -D`), nil
	}

	hookCtx := &core.HookContext{
		Event:     core.HookPreCreate,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "branch-create",
		Metadata:  map[string]interface{}{"git_operation": "branch-create", "branch": name, "checkout": checkout},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreCreate, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git branch create denied: %v", err)), nil
	}

	var cmdArgs []string
	var label string
	if checkout {
		cmdArgs = []string{"switch", "-c", name}
		label = "created and switched to"
	} else {
		cmdArgs = []string{"branch", name}
		label = "created branch"
	}
	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git branch create failed: %v\n%s", werr, output)), nil
	}

	hookCtx.Event = core.HookPostCreate
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostCreate, hookCtx)

	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: %s %s", label, name)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("%s: %s", label, name)), nil
}

func gitBranchDelete(ctx context.Context, engine *core.UltraFastEngine, repoRoot, name string, force bool) (*mcp.CallToolResult, error) {
	hookCtx := &core.HookContext{
		Event:     core.HookPreDelete,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "branch-delete",
		Metadata:  map[string]interface{}{"git_operation": "branch-delete", "branch": name, "force": force},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreDelete, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git branch delete denied: %v", err)), nil
	}

	deleteCmd := "-d"
	if force {
		deleteCmd = "-D"
	}
	output, werr := execGitCommandCtx(ctx, repoRoot, "git", "branch", deleteCmd, name)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git branch delete failed: %v\n%s", werr, output)), nil
	}

	hookCtx.Event = core.HookPostDelete
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostDelete, hookCtx)

	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: deleted branch %s", name)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Deleted branch: %s", name)), nil
}

func gitBranchSwitch(ctx context.Context, engine *core.UltraFastEngine, repoRoot, name string) (*mcp.CallToolResult, error) {
	hookCtx := &core.HookContext{
		Event:     core.HookPreWrite,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "branch-switch",
		Metadata:  map[string]interface{}{"git_operation": "branch-switch", "branch": name},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreWrite, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git switch denied: %v", err)), nil
	}
	output, werr := execGitCommandCtx(ctx, repoRoot, "git", "switch", name)
	if werr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git switch failed: %v\n%s", werr, output)), nil
	}
	hookCtx.Event = core.HookPostWrite
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostWrite, hookCtx)
	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: switched to %s", name)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("switched to: %s", name)), nil
}

// gitFetch updates remote-tracking refs. prune:true adds --prune (drops stale
// remote-tracking branches). Named remotes only — not a URL. No merge/pull.
func gitFetch(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	remote, _ := args["remote"].(string)
	if remote == "" {
		remote = "origin"
	}
	if errRes := rejectOptionLike("remote", remote); errRes != nil {
		return errRes, nil
	}
	prune := getBoolArg(args, "prune")

	resolved, rerr := resolveGitRemote(repoRoot, remote)
	if rerr != nil {
		return mcp.NewToolResultError(redactGitText(fmt.Sprintf("git fetch: cannot resolve remote %q: %v", remote, rerr))), nil
	}
	fetchDests := resolved.Fetch
	if len(fetchDests) == 0 {
		fetchDests = resolved.Push
	}
	if denied := rejectUnauthorizedRemotes(engine, fetchDests); denied != nil {
		return denied, nil
	}
	destLabel := formatResolvedRemote(resolved, true)

	hookCtx := &core.HookContext{
		Event:     core.HookPreWrite,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "fetch",
		Metadata:  map[string]interface{}{"git_operation": "fetch", "remote": remote, "prune": prune, "destination": redactGitDestinations(fetchDests)},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreWrite, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git fetch denied by hook: %v", err)), nil
	}

	cmdArgs := []string{"fetch"}
	if prune {
		cmdArgs = append(cmdArgs, "--prune")
	}
	cmdArgs = append(cmdArgs, remote)

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(redactGitText(fmt.Sprintf("git fetch failed: %v\n%s", werr, output))), nil
	}

	hookCtx.Event = core.HookPostWrite
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostWrite, hookCtx)

	label := destLabel
	if prune {
		label += " (prune)"
	}
	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: fetched %s", label)), nil
	}
	out := redactGitText(strings.TrimSpace(output))
	if out == "" {
		return mcp.NewToolResultText(fmt.Sprintf("Fetched %s", label)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Fetched %s\n%s", label, out)), nil
}

// gitPush pushes commits to a remote.
//
// params:
//   - remote string: remote name (default "origin")
//   - name   string: branch to push; when given, `--set-upstream` is included
//     so the first push of a new branch works without extra config
//   - force  bool:   true → --force-with-lease (never plain --force)
func gitPush(ctx context.Context, engine *core.UltraFastEngine, repoRoot string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	remote, _ := args["remote"].(string)
	if remote == "" {
		remote = "origin"
	}
	name, _ := args["name"].(string)
	force, _ := args["force"].(bool)

	resolved, rerr := resolveGitRemote(repoRoot, remote)
	if rerr != nil {
		return mcp.NewToolResultError(redactGitText(fmt.Sprintf("git push: cannot resolve remote %q: %v", remote, rerr))), nil
	}
	pushDests := resolved.Push
	if len(pushDests) == 0 {
		pushDests = resolved.Fetch
	}
	if denied := rejectUnauthorizedRemotes(engine, pushDests); denied != nil {
		return denied, nil
	}
	destLabel := formatResolvedRemote(resolved, true)

	hookCtx := &core.HookContext{
		Event:     core.HookPreWrite,
		ToolName:  "git",
		FilePath:  repoRoot,
		Operation: "push",
		Metadata:  map[string]interface{}{"git_operation": "push", "remote": remote, "branch": name, "force": force, "destination": redactGitDestinations(pushDests)},
	}
	if _, err := engine.GetHookManager().ExecuteHooks(ctx, core.HookPreWrite, hookCtx); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("git push denied by hook: %v", err)), nil
	}

	cmdArgs := []string{"push"}
	if force {
		cmdArgs = append(cmdArgs, "--force-with-lease")
	}
	if name != "" {
		cmdArgs = append(cmdArgs, "--set-upstream", remote, name)
	} else {
		cmdArgs = append(cmdArgs, remote)
	}

	output, werr := execGitCommandCtx(ctx, repoRoot, "git", cmdArgs...)
	if werr != nil {
		return mcp.NewToolResultError(redactGitText(fmt.Sprintf("git push failed: %v\n%s", werr, output))), nil
	}

	hookCtx.Event = core.HookPostWrite
	engine.GetHookManager().ExecuteHooks(ctx, core.HookPostWrite, hookCtx)

	target := destLabel
	if name != "" {
		target = destLabel + " (" + name + ")"
	}
	if engine.IsCompactMode() {
		return mcp.NewToolResultText(fmt.Sprintf("OK: pushed to %s", target)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Pushed to %s\n%s", target, redactGitText(strings.TrimSpace(output)))), nil
}

// execGitCommand executes a git command in the given directory.
//
// Security: arguments are passed straight to the git process via
// CreateProcess (Windows) / execve (Unix) — never through a command
// interpreter — so shell metacharacters (& | % ^ ") in commit messages,
// branch names or paths are inert. A previous version fell back to
// `cmd /c git <args>` on Windows, where cmd.exe re-parses the command
// line and interprets those metacharacters (command-injection vector).
// The fallback was removed: Go resolves and executes .cmd/.bat shims
// directly via exec.Command, so the cmd.exe path never fired in
// practice and only added attack surface.
//
// Repository config cannot name a program. runGitCaptured applies the
// overrides in git_safe.go after any caller -c, and passes the same
// pairs to Git children through GIT_CONFIG_COUNT.
//
// Implementation note: we use cmd.Run() with explicit Stdout/Stderr buffers
// instead of cmd.CombinedOutput(). CombinedOutput() internally re-assigns
// cmd.Stdout and cmd.Stderr to its own buffers and requires those fields
// to be unset when called; keeping caller-owned buffers lets us build a
// structured error message that distinguishes stdout from stderr.
const gitCaptureCap = 1 << 20

// gitIdentityArgs supplies a process-local author only when the repo has none.
// It does not write git config.
func gitIdentityArgs(ctx context.Context, repoRoot string) []string {
	email, err := execGitCommandCtx(ctx, repoRoot, "git", "config", "--get", "user.email")
	if err == nil && strings.TrimSpace(email) != "" {
		return nil
	}
	return []string{
		"-c", "user.name=filesystem-ultra",
		"-c", "user.email=filesystem-ultra@localhost",
	}
}

func execGitCommand(dir, command string, args ...string) (string, error) {
	return execGitCommandCtx(context.Background(), dir, command, args...)
}

func execGitCommandCtx(ctx context.Context, dir, command string, args ...string) (string, error) {
	return runGitCaptured(ctx, dir, command, args, true)
}

// execGitStdin runs git through the same hardened runner as execGitCommand,
// with stdin and without a repository selected via cwd or GIT_DIR. Used by
// git credential fill so a repo-local credential.helper cannot run.
func execGitStdin(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	return runGitCapturedIO(ctx, dir, "git", args, true, strings.NewReader(stdin), true)
}

func runGitCaptured(ctx context.Context, dir, command string, args []string, enumerate bool) (string, error) {
	return runGitCapturedIO(ctx, dir, command, args, enumerate, nil, false)
}

func runGitCapturedIO(ctx context.Context, dir, command string, args []string, enumerate bool, stdin io.Reader, dropRepoEnv bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	stdout, stderr, cut, err := runGitCapturedLimit(ctx, dir, command, args, enumerate, stdin, dropRepoEnv, gitCaptureCap)
	if cut {
		stdout += "\n[TRUNCADO: salida git cortada a 1MB]\n"
	}
	if err != nil && ctx.Err() == nil {
		return stdout + stderr, err
	}
	return stdout, err
}

// runGitCapturedLimit is the hardened run behind runGitCapturedIO, with the
// stdout cap as a parameter. It reports a cut as a flag and never adds a
// notice to stdout, so a caller that parses the output as data can refuse a
// partial listing instead of reading the notice as part of it. err is the
// context's error when the context ended, else the exit error with stderr.
func runGitCapturedLimit(ctx context.Context, dir, command string, args []string, enumerate bool, stdin io.Reader, dropRepoEnv bool, maxStdout int) (stdout, stderr string, cut bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var env []string
	if isGitBin(command) {
		var hardenErr error
		args, env, hardenErr = applyGitHardening(ctx, dir, command, args, enumerate)
		if hardenErr != nil {
			return "", "", false, hardenErr
		}
	}
	if dropRepoEnv && env != nil {
		env = stripGitRepoEnv(env)
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	outBuf := &cappedBuffer{max: maxStdout}
	errBuf := &cappedBuffer{max: 64 << 10}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	runErr := cmd.Run()
	// The stderr of git is redacted here, once: both the stderr returned and
	// the one embedded in the error below come out clean, so no error path has
	// to redact stderr on its own; the existing wrappers stay, because some
	// errors also carry stdout. stdout is never redacted: it carries diffs,
	// file contents and the output of git credential fill.
	stdout, stderr, cut = outBuf.String(), redactGitText(errBuf.String()), outBuf.cut
	switch {
	case runErr == nil:
		return stdout, stderr, cut, nil
	case ctx.Err() != nil:
		return stdout, stderr, cut, ctx.Err()
	default:
		return stdout, stderr, cut, fmt.Errorf("%v: %s", runErr, stderr)
	}
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.max <= 0 || c.buf.Len() >= c.max {
		c.cut = true
		return len(p), nil
	}
	remain := c.max - c.buf.Len()
	if len(p) > remain {
		_, _ = c.buf.Write(p[:remain])
		c.cut = true
		return len(p), nil
	}
	_, _ = c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }

// isDestructiveGitAction returns true for git operations that can cause data loss
// or are generally considered dangerous in an AI-driven environment.
//
// Important nuance for restore: `git restore --staged` is NOT destructive —
// it only moves staged changes back to the working tree (the equivalent of
// `git reset HEAD <path>`), it never discards work. Likewise `dry_run:true`
// performs no writes. Both should bypass the destructive gate so callers
// can use them safely without `force:true`.
func isDestructiveGitAction(action string, args map[string]any) bool {
	switch action {
	case "restore":
		staged, _ := args["staged"].(bool)
		// Non-destructive variant: unstage-only (`--staged` only moves staged → unstaged).
		// Working-tree restore or restore-with-rev discards changes → destructive.
		if staged {
			return false
		}
		return true
	case "branch":
		// Delete is opt-in via delete:true. `git branch -d` is safe by design
		// (git refuses unmerged). Escalation to `-D` is force inside gitBranch.
		return false
	case "commit":
		return false
	case "push":
		// A normal push is not destructive. A force push rewrites remote
		// history; flagging it here means it only proceeds when the caller
		// explicitly passed force:true (the gate above rejects otherwise).
		return getBoolArg(args, "force")
	case "stash":
		op, _ := args["stash_action"].(string)
		return op == "drop" || op == "pop"
	}
	return false
}

// validatePickaxe rejects an empty, NUL, newline, or oversized -S pattern.
// A leading "-" is allowed: gitLog concatenates it onto "-S" as one argv.
func validatePickaxe(pattern string) *mcp.CallToolResult {
	if pattern == "" {
		return mcp.NewToolResultError("invalid pickaxe: must not be empty")
	}
	if len(pattern) > 512 {
		return mcp.NewToolResultError("invalid pickaxe: must be at most 512 bytes")
	}
	if strings.Contains(pattern, "\x00") || strings.Contains(pattern, "\n") {
		return mcp.NewToolResultError("invalid pickaxe: must not contain NUL or newline")
	}
	return nil
}

// rejectOptionLike guards against git argument injection. User-supplied
// revisions, ranges and branch names are passed to git as positional
// arguments; a value beginning with "-" could be reinterpreted by git as an
// option (e.g. --output=<file>) instead of data. git itself forbids branch
// names and refs starting with "-", so rejecting them costs no legitimate use.
// Returns a non-nil error result if the value is option-like.
func rejectOptionLike(field, value string) *mcp.CallToolResult {
	if strings.HasPrefix(value, "-") {
		return mcp.NewToolResultError(fmt.Sprintf("invalid %s %q: value must not start with '-'", field, value))
	}
	return nil
}

// getBoolArg safely extracts a boolean argument
func getBoolArg(args map[string]any, key string) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}
