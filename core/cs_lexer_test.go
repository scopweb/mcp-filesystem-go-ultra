package core

import (
	"os"
	"path/filepath"
	"testing"
)

func csFindings(t *testing.T, src string) []AnalyzeFinding {
	t.Helper()
	p := filepath.Join(t.TempDir(), "Probe.cs")
	if err := os.WriteFile(p, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	res := AnalyzeSymbols(nil, p, "", 100)
	return res.Findings
}

func csByKindName(findings []AnalyzeFinding) map[string]AnalyzeFinding {
	out := map[string]AnalyzeFinding{}
	for _, f := range findings {
		out[f.Kind+" "+f.Symbol] = f
	}
	return out
}

// The regex path lost every method whose return type is generic with commas,
// and it had no constructor or property at all.
func TestCSharpLexer_GenericReturnConstructorAndProperties(t *testing.T) {
	src := `using System.Threading.Tasks;
using Microsoft.AspNetCore.Http;

namespace Catalog.API.Controllers
{
    [ApiController]
    [Route("api/v1/catalog")]
    public class CatalogApi : ControllerBase
    {
        private readonly ICatalogService _service;

        public CatalogApi(ICatalogService service)
        {
            _service = service;
        }

        public int PageSize { get; set; } = 20;

        public string Name => "catalog";

        public async Task<Results<Ok<CatalogItem>, NotFound>> GetItemById(int id)
        {
            var item = await _service.GetById(id);
            return item is null ? TypedResults.NotFound() : TypedResults.Ok(item);
        }

        public Task<bool> CreateItem(CatalogItem item)
        {
            return _service.Create(item);
        }

        public async Task<T?> FirstOrDefault<T>(System.Linq.IQueryable<T> query) where T : class
        {
            return await Task.FromResult(query.FirstOrDefault());
        }
    }
}
`
	findings := csFindings(t, src)
	if len(findings) != 7 {
		for _, f := range findings {
			t.Logf("%s %s %d-%d container=%q parser=%s status=%s", f.Kind, f.Symbol, f.StartLine, f.EndLine, f.Container, f.Parser, f.RangeStatus)
		}
		t.Fatalf("want 7 findings, got %d", len(findings))
	}
	by := csByKindName(findings)
	for key, want := range map[string][3]int{
		"type CatalogApi":       {8, 36, 0},
		"method CatalogApi":     {12, 15, 1},
		"prop PageSize":         {17, 17, 1},
		"prop Name":             {19, 19, 1},
		"method GetItemById":    {21, 25, 1},
		"method CreateItem":     {27, 30, 1},
		"method FirstOrDefault": {32, 35, 1},
	} {
		f, ok := by[key]
		if !ok {
			t.Fatalf("missing %s in %v", key, keysOf(by))
		}
		if f.StartLine != want[0] || f.EndLine != want[1] {
			t.Fatalf("%s range %d-%d, want %d-%d", key, f.StartLine, f.EndLine, want[0], want[1])
		}
		if want[2] == 1 && f.Container != "CatalogApi" {
			t.Fatalf("%s container = %q", key, f.Container)
		}
		if f.RangeStatus != symbolRangeExact || f.Parser != csParserName {
			t.Fatalf("%s status=%s parser=%s", key, f.RangeStatus, f.Parser)
		}
	}
	if got := by["method GetItemById"].Signature; got != "public async Task<Results<Ok<CatalogItem>, NotFound>> GetItemById(" {
		t.Fatalf("signature = %q", got)
	}
}

// A quote inside an interpolation hole is code, not the end of the literal.
func TestCSharpLexer_InterpolatedHoleWithNestedQuotes(t *testing.T) {
	src := `public class Dict
{
    public string Get(Dictionary<string, string> d)
    {
        return $"{d["key"]}";
    }
}
`
	by := csByKindName(csFindings(t, src))
	f, ok := by["type Dict"]
	if !ok || f.StartLine != 1 || f.EndLine != 7 || f.RangeStatus != symbolRangeExact {
		t.Fatalf("type Dict %+v", f)
	}
	m, ok := by["method Get"]
	if !ok || m.StartLine != 3 || m.EndLine != 6 || m.RangeStatus != symbolRangeExact {
		t.Fatalf("method Get %+v", m)
	}
}

// An indexer and an operator are not members the outline reports.
func TestCSharpLexer_SkipsIndexerOperatorAndField(t *testing.T) {
	src := `public class Ops
{
    private int _n;

    public int this[int i] { get; set; }

    public static Ops operator +(Ops a, Ops b) { return a; }
}
`
	findings := csFindings(t, src)
	if len(findings) != 1 || findings[0].Kind != "type" || findings[0].Symbol != "Ops" {
		for _, f := range findings {
			t.Logf("%s %s %d-%d", f.Kind, f.Symbol, f.StartLine, f.EndLine)
		}
		t.Fatalf("want only the type, got %d findings", len(findings))
	}
}

// The range starts at the modifiers, not at a doc comment or an attribute.
func TestCSharpLexer_StartLineIgnoresAttributesAndDocComment(t *testing.T) {
	src := `public class Api
{
    /// <summary>Doc</summary>
    [HttpGet("{id}")]
    public string Get(int id)
    {
        return "x";
    }
}
`
	by := csByKindName(csFindings(t, src))
	m, ok := by["method Get"]
	if !ok {
		t.Fatalf("missing method Get in %v", keysOf(by))
	}
	if m.StartLine != 5 || m.EndLine != 8 {
		t.Fatalf("method Get %d-%d, want 5-8", m.StartLine, m.EndLine)
	}
}

// An unterminated literal makes the file unsafe: the regex path answers with
// unavailable ranges instead of an invented one.
func TestCSharpLexer_FallsBackWhenTheFileCannotBeRead(t *testing.T) {
	src := `public class Broken
{
    public void M()
    {
        var s = @"unterminated
    }
}
`
	findings := csFindings(t, src)
	if len(findings) == 0 {
		t.Fatal("the regex fallback must still report the declarations")
	}
	for _, f := range findings {
		if f.Parser != "regex-brace" {
			t.Fatalf("%s %s parser = %s, want the regex fallback", f.Kind, f.Symbol, f.Parser)
		}
		if f.RangeStatus != symbolRangeUnavailable {
			t.Fatalf("%s %s status = %s, want unavailable", f.Kind, f.Symbol, f.RangeStatus)
		}
	}
}

// A Blazor @code block is the body of a generated partial class: its members
// have no enclosing type in the source.
func TestCSharpLexer_RazorCodeBlockMembers(t *testing.T) {
	src := "@page \"/counter\"\n<h1>@count</h1>\n@code {\n    private int count = 0;\n\n    public int Count => count;\n\n    private void Increment()\n    {\n        count++;\n    }\n}\n"
	p := filepath.Join(t.TempDir(), "Counter.razor")
	if err := os.WriteFile(p, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	by := csByKindName(AnalyzeSymbols(nil, p, "", 100).Findings)
	if _, ok := by["method Increment"]; !ok {
		t.Fatalf("missing method Increment in %v", keysOf(by))
	}
	if got := by["method Increment"]; got.StartLine != 8 || got.EndLine != 11 || got.Container != "" {
		t.Fatalf("Increment %d-%d container=%q, want 8-11 with no container", got.StartLine, got.EndLine, got.Container)
	}
	if got := by["prop Count"]; got.StartLine != 6 || got.EndLine != 6 {
		t.Fatalf("Count %d-%d, want 6-6", got.StartLine, got.EndLine)
	}
	if len(by) != 2 {
		t.Fatalf("want the property and the method only, got %v", keysOf(by))
	}
}

// The result names the parser that answered, so a C# answer no longer claims
// the regex path.
func TestCSharpLexer_ToolNamesTheParserThatAnswered(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cs := write("Probe.cs", `public class A
{
    public void M() { }
}
`)
	js := write("probe.js", "function f() {}\n")
	broken := write("Broken.cs", `public class B
{
    public void M()
    {
        var s = @"unterminated
    }
}
`)

	if got := AnalyzeSymbols(nil, cs, "", 100).Tool; got != csParserName {
		t.Fatalf("C# tool = %q, want %q", got, csParserName)
	}
	if got := AnalyzeSymbols(nil, js, "", 100).Tool; got != "regex" {
		t.Fatalf("JS tool = %q, want regex", got)
	}
	if got := AnalyzeSymbols(nil, broken, "", 100).Tool; got != "regex" {
		t.Fatalf("unreadable C# tool = %q, want regex", got)
	}
	if got := AnalyzeSymbols(nil, dir, "", 100).Tool; got != "text" {
		t.Fatalf("mixed directory tool = %q, want text", got)
	}
}

func keysOf(m map[string]AnalyzeFinding) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
