package core

import (
	"context"
	"fmt"
	"strings"
)

type ctxEditPolicyKey struct{}

// Path-aware risk floors live in path_risk.go (PathFloorFor / ApplyPathFloor).

// EditPolicy is the opt-in E4 strict-matching contract. Default (zero value)
// preserves historical fallback behaviour. Strict matching is exact except
// CRLF/LF (normalized only for search); tab/space folding requires
// tolerant_whitespace.
type EditPolicy struct {
	Strict          bool
	ExpectedMatches *int
}

// WithEditPolicy attaches matching policy to ctx for EditFile/MultiEdit.
func WithEditPolicy(ctx context.Context, p EditPolicy) context.Context {
	if !p.Strict && p.ExpectedMatches == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxEditPolicyKey{}, p)
}

func editPolicyFrom(ctx context.Context) EditPolicy {
	p, _ := ctx.Value(ctxEditPolicyKey{}).(EditPolicy)
	return p
}

// MatchLineNumbers returns 1-based line numbers of non-overlapping needle matches.
func MatchLineNumbers(content, needle string) []int {
	if needle == "" {
		return nil
	}
	ranges := findEOLTolerantRanges(content, needle)
	if len(ranges) == 0 {
		return nil
	}
	lines := make([]int, 0, len(ranges))
	for _, r := range ranges {
		lines = append(lines, lineNumberAtOrig(content, r[0]))
	}
	return lines
}

func formatMatchCountError(content, needle string, got, want int) error {
	locs := MatchLineNumbers(content, needle)
	if len(locs) > 12 {
		locs = locs[:12]
	}
	where := "none"
	if len(locs) > 0 {
		parts := make([]string, len(locs))
		for i, n := range locs {
			parts[i] = fmt.Sprintf("%d", n)
		}
		where = strings.Join(parts, ", ")
	}
	return fmt.Errorf("old_text matched %d time(s) (expected %d). Candidates at lines: %s. Quote more context, split the edit, or set expected_matches", got, want, where)
}

// CheckAmbiguity refuses an old_text that matches a different number of times
// than the caller asked for (one, unless expected_matches says otherwise).
// performIntelligentEdit replaces every occurrence, so without this a second
// match would change text the caller never quoted. Zero matches pass when not
// strict: the fallback ladder may still find the text.
func (p EditPolicy) CheckAmbiguity(content, needle string, tolerantWhitespace bool) error {
	want := 1
	if p.ExpectedMatches != nil {
		want = *p.ExpectedMatches
	}
	got := countOccurrencesTolerant(content, needle, tolerantWhitespace)
	if got == want {
		return nil
	}
	if got > 1 || p.Strict || p.ExpectedMatches != nil {
		return formatMatchCountError(content, needle, got, want)
	}
	return nil
}

func (p EditPolicy) checkMatchCount(content, needle string, got int) error {
	want := 0
	if p.ExpectedMatches != nil {
		want = *p.ExpectedMatches
		if want < 1 {
			return fmt.Errorf(`parameter "expected_matches": must be an integer >= 1`)
		}
	} else if p.Strict {
		want = 1
	} else {
		return nil
	}
	if got != want {
		return formatMatchCountError(content, needle, got, want)
	}
	return nil
}
