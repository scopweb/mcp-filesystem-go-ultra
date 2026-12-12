package core

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// csParserName identifies the C# lexer in findings and in context_pack.
const csParserName = "cs-lexer"

// csMember is one declaration the lexer recognized.
type csMember struct {
	Kind      string // type | method | prop
	Name      string
	StartLine int // first line of the declaration, attributes excluded
	EndLine   int // line of the closing brace or the semicolon
	Container string
	SigStart  int // byte offset of the declaration text
	SigEnd    int // byte offset just past the signature text
}

var (
	csTypeDeclRe  = regexp.MustCompile(`\b(class|struct|interface|record|enum)\s+(?:class\s+|struct\s+)?([A-Za-z_][\w]*)`)
	csNamespaceRe = regexp.MustCompile(`\bnamespace\b`)
	csTailIdentRe = regexp.MustCompile(`([A-Za-z_][\w]*)\s*$`)
	csWhereRe     = regexp.MustCompile(`(?s)\bwhere\b.*$`)
)

// csKeywords are identifiers that must never be reported as a member name: a
// control-flow or accessor keyword can only reach the member scan when the
// walk is misaligned, and reporting it would invent a symbol.
var csKeywords = map[string]bool{
	"if": true, "for": true, "foreach": true, "while": true, "switch": true,
	"using": true, "lock": true, "catch": true, "fixed": true, "return": true,
	"new": true, "nameof": true, "typeof": true, "sizeof": true, "default": true,
	"checked": true, "unchecked": true, "when": true, "base": true, "this": true,
	"await": true, "else": true, "do": true, "try": true, "finally": true,
	"get": true, "set": true, "init": true, "add": true, "remove": true,
	"where": true, "operator": true,
}

// csOutline returns the declarations of a C# source file. ok is false when the
// lexer cannot read the file safely (an unterminated literal, or delimiters
// that do not balance); the caller then keeps the regex path, which reports an
// unavailable range instead of guessing one.
//
// implicitType makes the root scope a type body. A Blazor @code block is the
// body of a generated partial class, so its members have no enclosing type in
// the source; a plain .cs file keeps a namespace root, where only top-level
// statements live.
func csOutline(content string, implicitType bool) ([]csMember, bool) {
	blanked, ok := csBlank(content)
	if !ok || !csBalanced(blanked) {
		return nil, false
	}
	starts := csLineStarts(blanked)
	members := csWalk(blanked, starts, implicitType)
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].StartLine != members[j].StartLine {
			return members[i].StartLine < members[j].StartLine
		}
		if members[i].EndLine != members[j].EndLine {
			return members[i].EndLine < members[j].EndLine
		}
		return members[i].Name < members[j].Name
	})
	return members, true
}

// csBlank replaces every comment, string and character literal with spaces,
// keeping length and newlines so byte offsets still map to the original text.
// A preprocessor line is blanked only at the start of a line.
func csBlank(content string) (string, bool) {
	out := []byte(content)
	n := len(content)
	fill := func(a, b int) {
		if b > n {
			b = n
		}
		for k := a; k < b; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
	}
	bol := true
	for i := 0; i < n; {
		c := content[i]
		if c == '\n' {
			bol = true
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v' {
			i++
			continue
		}
		if bol && c == '#' {
			j := strings.IndexByte(content[i:], '\n')
			if j < 0 {
				fill(i, n)
				return string(out), true
			}
			fill(i, i+j)
			i += j
			continue
		}
		bol = false
		switch {
		case c == '/' && i+1 < n && content[i+1] == '/':
			j := strings.IndexByte(content[i:], '\n')
			if j < 0 {
				fill(i, n)
				return string(out), true
			}
			fill(i, i+j)
			i += j
		case c == '/' && i+1 < n && content[i+1] == '*':
			j := strings.Index(content[i+2:], "*/")
			if j < 0 {
				return "", false
			}
			fill(i, i+2+j+2)
			i = i + 2 + j + 2
		case c == '"' || c == '\'' || c == '$' || c == '@':
			end, ok := csLiteralEnd(content, i)
			if !ok {
				return "", false
			}
			if end > i {
				fill(i, end)
				i = end
			} else {
				i++
			}
		default:
			i++
		}
	}
	return string(out), true
}

// csLiteralEnd returns the index just past the literal that starts at i, or i
// when the bytes at i are not a literal. ok is false when a literal never
// closes, which makes the whole file unsafe to outline.
func csLiteralEnd(s string, i int) (int, bool) {
	j := i
	dollars := 0
	verbatim := false
	for j < len(s) && (s[j] == '$' || s[j] == '@') {
		if s[j] == '$' {
			dollars++
		} else {
			verbatim = true
		}
		j++
	}
	if j >= len(s) {
		return i, true
	}
	if s[j] == '\'' {
		if dollars > 0 || verbatim {
			return i, true
		}
		return csCharEnd(s, j), true
	}
	if s[j] != '"' {
		return i, true
	}
	q := 0
	for j+q < len(s) && s[j+q] == '"' {
		q++
	}
	if q >= 3 {
		// Raw string: it closes at the first run of the same length.
		at := strings.Index(s[j+q:], strings.Repeat(`"`, q))
		if at < 0 {
			return 0, false
		}
		return j + q + at + q, true
	}
	if q == 2 {
		return j + 2, true
	}
	k := j + q
	for k < len(s) {
		c := s[k]
		if verbatim {
			if c == '"' {
				if k+1 < len(s) && s[k+1] == '"' {
					k += 2
					continue
				}
				return k + 1, true
			}
		} else {
			if c == '\\' {
				k += 2
				continue
			}
			if c == '"' {
				return k + 1, true
			}
			if c == '\n' {
				// A stray quote: the literal cannot span a line break.
				return k, true
			}
		}
		if dollars > 0 {
			if c == '{' {
				if k+1 < len(s) && s[k+1] == '{' {
					k += 2
					continue
				}
				end, ok := csHoleEnd(s, k+1)
				if !ok {
					return 0, false
				}
				k = end
				continue
			}
			if c == '}' && k+1 < len(s) && s[k+1] == '}' {
				k += 2
				continue
			}
		}
		k++
	}
	if verbatim {
		return 0, false
	}
	return len(s), true
}

// csCharEnd returns the index just past a character literal, or i when the
// apostrophe does not start one. A lone apostrophe stays ordinary text.
func csCharEnd(s string, i int) int {
	k := i + 1
	for k < len(s) && k-i <= 12 {
		c := s[k]
		if c == '\\' {
			k += 2
			continue
		}
		if c == '\'' {
			return k + 1
		}
		if c == '\n' {
			return i
		}
		k++
	}
	return i
}

// csHoleEnd returns the index just past the '}' that closes an interpolation
// hole. The bytes inside a hole are code, so strings, comments and nested
// interpolations inside it have to be read as such.
func csHoleEnd(s string, i int) (int, bool) {
	depth := 1
	for i < len(s) {
		c := s[i]
		switch {
		case c == '{':
			depth++
			i++
		case c == '}':
			depth--
			i++
			if depth == 0 {
				return i, true
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return 0, false
			}
			i += j
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return 0, false
			}
			i = i + 2 + j + 2
		case c == '"' || c == '\'' || c == '$' || c == '@':
			end, ok := csLiteralEnd(s, i)
			if !ok {
				return 0, false
			}
			if end > i {
				i = end
			} else {
				i++
			}
		default:
			i++
		}
	}
	return 0, false
}

// csBalanced reports whether every bracket pair closes. A misread literal
// almost always leaves a delimiter open, and an unclosed delimiter means the
// walk cannot be trusted.
func csBalanced(b string) bool {
	var curly, paren, square int
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '{':
			curly++
		case '}':
			curly--
		case '(':
			paren++
		case ')':
			paren--
		case '[':
			square++
		case ']':
			square--
		}
		if curly < 0 || paren < 0 || square < 0 {
			return false
		}
	}
	return curly == 0 && paren == 0 && square == 0
}

func csLineStarts(b string) []int {
	starts := []int{0}
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// csLineAt is the 1-based line of a byte offset.
func csLineAt(starts []int, pos int) int {
	return sort.SearchInts(starts, pos+1)
}

type csFrame struct {
	kind      string // type | method | prop | ns | block
	member    csMember
	hasMember bool
	container string // container for members declared inside this frame
}

// csWalk reads the blanked source and collects declarations. Only braces and
// semicolons outside parentheses are structural, so an initializer or a lambda
// inside a parameter list cannot open a member.
func csWalk(b string, starts []int, implicitType bool) []csMember {
	var out []csMember
	var stack []csFrame
	hstart := 0
	pdepth := 0
	rootKind := "ns"
	if implicitType {
		rootKind = "type"
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == '(' {
			pdepth++
			continue
		}
		if c == ')' {
			if pdepth > 0 {
				pdepth--
			}
			continue
		}
		if c != '{' && c != ';' && c != '}' {
			continue
		}
		if pdepth > 0 {
			continue
		}
		h := b[hstart:i]
		attrLen := csAttrLen(h)
		off := hstart + attrLen
		h2 := h[attrLen:]
		parentKind := rootKind
		parentContainer := ""
		if len(stack) > 0 {
			parentKind = stack[len(stack)-1].kind
			parentContainer = stack[len(stack)-1].container
		}
		declStart := csDeclStart(b, hstart, i)

		switch c {
		case '{':
			frame := csFrame{kind: "block", container: parentContainer}
			if name, nameStart, nameEnd, ok := csTypeDecl(h2); ok && (parentKind == "ns" || parentKind == "type") &&
				!strings.Contains(h2[:nameStart], "(") && !strings.Contains(h2[:nameStart], "=") {
				frame.kind = "type"
				frame.hasMember = true
				frame.member = csMember{
					Kind: "type", Name: name,
					StartLine: csLineAt(starts, declStart),
					Container: parentContainer,
					SigStart:  declStart, SigEnd: off + nameEnd,
				}
				frame.container = name
			} else if csNamespaceRe.MatchString(h2) && parentKind == "ns" {
				frame.kind = "ns"
			} else if parentKind == "type" {
				if m, ok := csMemberFromHeader(h2, off, declStart, starts, parentContainer); ok {
					frame.kind = m.Kind
					frame.hasMember = true
					frame.member = m
				}
			}
			stack = append(stack, frame)
		case ';':
			if parentKind != "ns" && parentKind != "type" {
				break
			}
			if name, nameStart, nameEnd, ok := csTypeDecl(h2); ok &&
				!strings.Contains(h2[:nameStart], "(") && !strings.Contains(h2[:nameStart], "=") {
				out = append(out, csMember{
					Kind: "type", Name: name,
					StartLine: csLineAt(starts, declStart),
					EndLine:   csLineAt(starts, i),
					Container: parentContainer,
					SigStart:  declStart, SigEnd: off + nameEnd,
				})
				break
			}
			if parentKind != "type" {
				break
			}
			if m, ok := csMemberFromStatement(h2, off, declStart, starts, parentContainer); ok {
				m.EndLine = csLineAt(starts, i)
				out = append(out, m)
			}
		default:
			if len(stack) == 0 {
				break
			}
			frame := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if frame.hasMember {
				m := frame.member
				m.EndLine = csLineAt(starts, i)
				out = append(out, m)
			}
		}
		hstart = i + 1
	}
	return out
}

// csMemberFromHeader reads a member whose body opens with a brace.
func csMemberFromHeader(h2 string, off, declStart int, starts []int, container string) (csMember, bool) {
	if name, paren, ok := csNameBeforeParen(h2); ok && !csKeywords[name] && csTokens(h2[:paren]) >= 1 {
		return csMember{
			Kind: "method", Name: name,
			StartLine: csLineAt(starts, declStart),
			Container: container,
			SigStart:  declStart, SigEnd: off + paren + 1,
		}, true
	}
	if !strings.Contains(h2, "(") && !strings.Contains(h2, "=") && !strings.Contains(h2, "this[") {
		if name, _, nameEnd, ok := csTailIdent(h2); ok && !csKeywords[name] && csTokens(h2) >= 2 {
			return csMember{
				Kind: "prop", Name: name,
				StartLine: csLineAt(starts, declStart),
				Container: container,
				SigStart:  declStart, SigEnd: off + nameEnd,
			}, true
		}
	}
	return csMember{}, false
}

// csMemberFromStatement reads a member that ends with a semicolon: an
// expression body, or a signature in an interface.
func csMemberFromStatement(h2 string, off, declStart int, starts []int, container string) (csMember, bool) {
	if arrow := strings.Index(h2, "=>"); arrow >= 0 {
		pre := h2[:arrow]
		if name, paren, ok := csNameBeforeParen(pre); ok && !csKeywords[name] {
			return csMember{
				Kind: "method", Name: name,
				StartLine: csLineAt(starts, declStart),
				Container: container,
				SigStart:  declStart, SigEnd: off + paren + 1,
			}, true
		}
		if !strings.Contains(pre, "(") && !strings.Contains(pre, "this[") {
			if name, _, nameEnd, ok := csTailIdent(pre); ok && !csKeywords[name] && csTokens(pre) >= 2 {
				return csMember{
					Kind: "prop", Name: name,
					StartLine: csLineAt(starts, declStart),
					Container: container,
					SigStart:  declStart, SigEnd: off + nameEnd,
				}, true
			}
		}
		return csMember{}, false
	}
	name, paren, ok := csNameBeforeParen(h2)
	if !ok || csKeywords[name] || paren < 0 {
		return csMember{}, false
	}
	if strings.Contains(h2[:paren], "=") {
		return csMember{}, false
	}
	head := strings.TrimRight(csWhereRe.ReplaceAllString(h2, ""), " \t\r\n")
	if !strings.HasSuffix(head, ")") || csTokens(h2[:paren]) < 2 {
		return csMember{}, false
	}
	return csMember{
		Kind: "method", Name: name,
		StartLine: csLineAt(starts, declStart),
		Container: container,
		SigStart:  declStart, SigEnd: off + paren + 1,
	}, true
}

// csTypeDecl returns the name of a type declaration in h, with the offsets of
// the name inside h.
func csTypeDecl(h string) (name string, nameStart, nameEnd int, ok bool) {
	loc := csTypeDeclRe.FindStringSubmatchIndex(h)
	if loc == nil {
		return "", 0, 0, false
	}
	nameStart, nameEnd = loc[4], loc[5]
	for nameEnd < len(h) {
		r, size := utf8.DecodeRuneInString(h[nameEnd:])
		if !csIdentRune(r) {
			break
		}
		nameEnd += size
	}
	return h[nameStart:nameEnd], nameStart, nameEnd, true
}

// csTailIdent returns the identifier that ends h, with its offsets.
func csTailIdent(h string) (name string, nameStart, nameEnd int, ok bool) {
	loc := csTailIdentRe.FindStringSubmatchIndex(h)
	if loc == nil {
		return "", 0, 0, false
	}
	nameStart, nameEnd = loc[2], loc[3]
	for nameEnd < len(h) {
		r, size := utf8.DecodeRuneInString(h[nameEnd:])
		if !csIdentRune(r) {
			break
		}
		nameEnd += size
	}
	return h[nameStart:nameEnd], nameStart, nameEnd, true
}

// csNameBeforeParen returns the member name in front of the parameter list of
// h and the offset of that '(' inside h. Generic arguments of the name are
// skipped, and a '=' or ';' before any parenthesis means h is not a member.
func csNameBeforeParen(h string) (string, int, bool) {
	depth := 0
	for i := 0; i < len(h); i++ {
		switch h[i] {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		case '(':
			if depth > 0 {
				continue
			}
			pre := strings.TrimRight(h[:i], " \t\r\n")
			if strings.HasSuffix(pre, ">") {
				pre = csStripGenericArgs(pre)
			}
			name, _, _, ok := csTailIdent(pre)
			if !ok {
				return "", i, false
			}
			return name, i, true
		case '=', ';', '{':
			return "", -1, false
		}
	}
	return "", -1, false
}

// csStripGenericArgs removes the trailing generic argument list of a name.
func csStripGenericArgs(s string) string {
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case '>':
			depth++
		case '<':
			depth--
			if depth == 0 {
				return strings.TrimRight(s[:i], " \t\r\n")
			}
		}
	}
	return s
}

// csAttrLen returns the length of the leading attribute groups of h, or 0 when
// h does not start with one.
func csAttrLen(h string) int {
	i := 0
	for i < len(h) && csSpace(h[i]) {
		i++
	}
	start := i
	for i < len(h) && h[i] == '[' {
		j := strings.IndexByte(h[i:], ']')
		if j < 0 {
			break
		}
		i += j + 1
		for i < len(h) && csSpace(h[i]) {
			i++
		}
	}
	if i == start {
		return 0
	}
	return i
}

// csDeclStart returns the offset where the declaration text begins: after
// whitespace and attribute groups, so the reported range starts at the
// modifiers instead of at an attribute or a doc comment. b is the blanked
// text, where comments and string literals are already spaces.
func csDeclStart(b string, i, limit int) int {
	for i < limit {
		c := b[i]
		if csSpace(c) {
			i++
			continue
		}
		if c == '[' {
			depth := 0
			j := i
			for ; j < limit; j++ {
				if b[j] == '[' {
					depth++
				} else if b[j] == ']' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j >= limit {
				return i
			}
			i = j + 1
			continue
		}
		return i
	}
	return limit
}

// csTokens counts whitespace-separated tokens.
func csTokens(s string) int {
	n := 0
	inToken := false
	for i := 0; i < len(s); i++ {
		if csSpace(s[i]) {
			inToken = false
			continue
		}
		if !inToken {
			n++
			inToken = true
		}
	}
	return n
}

func csSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
}

func csIdentRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// csSignature returns the declaration text of a member, bounded like the regex
// path's signature.
func csSignature(content string, m csMember) string {
	if m.SigStart < 0 || m.SigEnd <= m.SigStart || m.SigEnd > len(content) {
		return ""
	}
	sig := strings.TrimSpace(content[m.SigStart:m.SigEnd])
	if len(sig) > 180 {
		sig = sig[:180]
	}
	return sig
}

// scanCSharpSymbols appends the declarations of a C# source file. It reports
// false when the lexer cannot read the file safely, so the caller keeps the
// regex path and its unavailable ranges instead of guessing.
func scanCSharpSymbols(res *AnalyzeResult, path, content, query, hash string, implicitType bool) bool {
	members, ok := csOutline(content, implicitType)
	if !ok {
		return false
	}
	lowerQuery := strings.ToLower(query)
	for _, m := range members {
		if query != "" && !strings.Contains(strings.ToLower(m.Name), lowerQuery) {
			continue
		}
		res.Findings = append(res.Findings, AnalyzeFinding{
			Path:        path,
			Line:        m.StartLine,
			Symbol:      m.Name,
			Kind:        m.Kind,
			Message:     m.Kind + " " + m.Name,
			Severity:    "info",
			ContentHash: hash,
			StartLine:   m.StartLine,
			EndLine:     m.EndLine,
			Container:   m.Container,
			Signature:   csSignature(content, m),
			RangeKind:   symbolRangeDeclaration,
			RangeStatus: symbolRangeExact,
			Parser:      csParserName,
		})
	}
	return true
}
