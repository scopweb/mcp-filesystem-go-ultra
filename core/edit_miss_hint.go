package core

import (
	"fmt"
	"regexp"
	"strings"
)

// readLinePrefix is a read_file text-block prefix: "N " (current) or
// cat -n (6-wide + tab), which older replies still use.
var readLinePrefix = regexp.MustCompile("^(?:[ ]{0,5}[0-9]{1,6}\\t|[0-9]{1,7} )")

// EditMissHint explains a failed old_text match when the quote is a known
// model mistake and the file contains the corrected text. It never rewrites
// the file. Empty means there is no specific hint.
func EditMissHint(content, oldText string) string {
	if oldText == "" || strings.Contains(content, oldText) {
		return ""
	}
	var hints []string
	if stripped, ok := stripReadLinePrefix(oldText); ok && stripped != "" && strings.Contains(content, stripped) {
		hints = append(hints, "old_text looks like a read_file text block with line numbers. Strip that prefix (N space, or 6-wide + tab) and retry; do not include it in old_text. structuredContent.content is the raw body.")
	}
	if unquoted, ok := unescapeQuotedEdit(oldText); ok && strings.Contains(content, unquoted) {
		hints = append(hints, "old_text has escaped quotes. The file contains the same text with real quotes. Send the quotes unescaped.")
	}
	return strings.Join(hints, " ")
}

func stripReadLinePrefix(oldText string) (string, bool) {
	nl := "\n"
	trailing := strings.HasSuffix(oldText, nl)
	lines := strings.Split(oldText, nl)
	if trailing && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "", false
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		if !readLinePrefix.MatchString(line) {
			return "", false
		}
		out[i] = readLinePrefix.ReplaceAllString(line, "")
	}
	body := strings.Join(out, nl)
	if trailing {
		body += nl
	}
	return body, true
}

func unescapeQuotedEdit(oldText string) (string, bool) {
	if !strings.Contains(oldText, "\\\"") {
		return "", false
	}
	unquoted := strings.ReplaceAll(oldText, "\\\"", "\"")
	if unquoted == oldText {
		return "", false
	}
	return unquoted, true
}

func editMissError(content, oldText string) error {
	msg := fmt.Sprintf("no matches found for text: %q", oldText)
	if hint := EditMissHint(content, oldText); hint != "" {
		msg += ". " + hint
	}
	return fmt.Errorf("%s", msg)
}
