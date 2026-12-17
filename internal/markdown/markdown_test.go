package markdown

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func dests(doc *Document) []string {
	var out []string
	for _, l := range doc.Links {
		out = append(out, string(l.Kind)+" "+l.Dest)
	}
	return out
}

func TestInlineLinksAndImages(t *testing.T) {
	doc := Parse([]byte(`See [the docs](docs/guide.md#install "Guide") and ![logo](img/logo.png).
A [link with (parens)](https://example.com/wiki/Go_(language)) and [angle](<my file.md>).
[![badge](https://img.shields.io/badge.svg)](https://ci.example.com/run)
Empty [nothing]() is ignored.`))
	want := []string{
		"inline docs/guide.md#install",
		"image img/logo.png",
		"inline https://example.com/wiki/Go_(language)",
		"inline my file.md",
		"image https://img.shields.io/badge.svg",
		"inline https://ci.example.com/run",
	}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestPositions(t *testing.T) {
	doc := Parse([]byte("# Title\n\nSome ünïcode then [x](a.md)\n"))
	if len(doc.Links) != 1 {
		t.Fatalf("links: %+v", doc.Links)
	}
	if l := doc.Links[0]; l.Line != 3 || l.Col != 23 {
		t.Fatalf("position = %d:%d, want 3:23", l.Line, l.Col)
	}
}

func TestReferences(t *testing.T) {
	doc := Parse([]byte(`Read [the guide][guide], the [FAQ][] and [Changelog].
A typo: [broken][nope]. A task list item:

- [x] done

[guide]: ./GUIDE.md
[faq]: <docs/faq file.md> "FAQ"
[changelog]:
  https://example.com/changes
[^1]: a footnote, not a link
`))
	want := []string{
		"reference ./GUIDE.md",
		"reference docs/faq file.md",
		"reference https://example.com/changes",
		"undefined nope",
		"definition ./GUIDE.md",
		"definition docs/faq file.md",
		"definition https://example.com/changes",
	}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestCodeIsSkipped(t *testing.T) {
	doc := Parse([]byte("---\nhomepage: https://front.example\n---\n" +
		"Run `curl https://inline.example/x` or ``a ` [b](c) ``.\n\n" +
		"```bash\ncurl https://fenced.example\n[x](y.md)\n```\n\n" +
		"~~~~\n```\nhttps://tilde.example\n~~~~\n\n" +
		"<!-- [old](gone.md) https://comment.example -->\n" +
		"Real: https://real.example/page.\n"))
	want := []string{"bare https://real.example/page"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestUnclosedFenceRunsToEnd(t *testing.T) {
	doc := Parse([]byte("[a](a.md)\n```\n[b](b.md)\n"))
	if got := dests(doc); !reflect.DeepEqual(got, []string{"inline a.md"}) {
		t.Fatalf("got %q", got)
	}
}

func TestAutolinksBareAndHTML(t *testing.T) {
	doc := Parse([]byte(`<https://auto.example/a> and <mailto:me@example.com> and <me@example.com>.
Bare https://bare.example/x?y=1, then (https://paren.example/a_(b)) and https://end.example!
<a href="https://html.example/a">a</a> <img src='img/pic.png' alt="pic">
\[not a link](nope.md)`))
	want := []string{
		"autolink https://auto.example/a",
		"autolink mailto:me@example.com",
		"bare https://bare.example/x?y=1",
		"bare https://paren.example/a_(b)",
		"bare https://end.example",
		"html https://html.example/a",
		"html img/pic.png",
	}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestEscapesAndEntities(t *testing.T) {
	doc := Parse([]byte(`[a](path/with\)paren.md) [b](https://x.example/?a=1&amp;b=2)`))
	want := []string{"inline path/with)paren.md", "inline https://x.example/?a=1&b=2"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestLinkTextAcrossLines(t *testing.T) {
	doc := Parse([]byte("A [long link\ntext](a.md) but [not\n\nacross](b.md) paragraphs."))
	if got := dests(doc); !reflect.DeepEqual(got, []string{"inline a.md"}) {
		t.Fatalf("got %q", got)
	}
}

func TestAnchors(t *testing.T) {
	doc := Parse([]byte(`# Getting Started
## The ` + "`run`" + ` command!
## Getting started
### Über [links](x.md) & more
Setext heading
==============

Second one
---
` + "```" + `
# not a heading
` + "```" + `
<a id="Custom-Spot"></a>
<h2 name='legacy'>x</h2>
## Q&A: what's new? #
`))
	want := []string{
		"getting-started", "the-run-command", "getting-started-1", "über-links--more",
		"setext-heading", "second-one", "custom-spot", "legacy", "x", "qa-whats-new",
	}
	for _, a := range want {
		if !doc.Anchors[a] {
			t.Errorf("missing anchor %q in %v", a, doc.Anchors)
		}
	}
	if doc.Anchors["not-a-heading"] {
		t.Error("heading inside code block was counted")
	}
	if len(doc.Anchors) != len(want) {
		t.Errorf("anchors = %v", doc.Anchors)
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Hello, World!":           "hello-world",
		"  API v2.0 (beta)  ":     "api-v20-beta",
		"snake_case and kebab-ok": "snake_case-and-kebab-ok",
		"Two  spaces":             "two--spaces",
		"Résumé 日本語":              "résumé-日本語",
		"![icon](i.png) Setup":    "-setup",
		"<em>Bold</em> move":      "bold-move",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestColumnsCountCharactersOfTheOriginal(t *testing.T) {
	// The code span is masked byte by byte; the column must still count "ü" once.
	doc := Parse([]byte("`ü` [x](a.md)"))
	if l := doc.Links[0]; l.Line != 1 || l.Col != 9 {
		t.Fatalf("position = %d:%d, want 1:9", l.Line, l.Col)
	}
}

func TestByteOrderMark(t *testing.T) {
	doc := Parse([]byte("\ufeff# Title\n[x](a.md)\n"))
	if !doc.Anchors["title"] {
		t.Fatalf("anchors = %v", doc.Anchors)
	}
	if l := doc.Links[0]; l.Line != 2 || l.Col != 5 {
		t.Fatalf("position = %d:%d", l.Line, l.Col)
	}
}

func TestIndentedCodeIsSkipped(t *testing.T) {
	doc := Parse([]byte("Example:\n\n    [code](code.md) https://code.example.org\n\n" +
		"\tcurl https://tab.example.org\n\n" +
		"A paragraph\n    [lazy](lazy.md) continues it.\n\n" +
		"- item\n\n    [item](item.md) belongs to the item.\n\n" +
		"10. item\n\n        [code](deep.md) is code inside the item.\n"))
	want := []string{"inline lazy.md", "inline item.md"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestFencesUnderListItemsAndQuotes(t *testing.T) {
	doc := Parse([]byte("1. Install:\n\n    ```sh\n    curl https://list.example.org/x\n\n    [x](fenced.md)\n    ```\n\n" +
		"> ```\n> [q](quoted.md)\n> ```\n> [ok](ok.md)\n\n" +
		"````\n```\n[still](code.md)\n````\n[after](after.md)\n"))
	want := []string{"inline ok.md", "inline after.md"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestCommentsAndCodeSpansDoNotOverlap(t *testing.T) {
	doc := Parse([]byte("`<!--` [real](real.md) and `-->`\n<!-- `a [hidden](hidden.md) -->\n[after](after.md)\n" +
		"<!--\n\n[c](c.md)\n\n--> <!--> [empty](empty.md)\n"))
	want := []string{"inline real.md", "inline after.md", "inline empty.md"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestDefinitionsInBlockQuotesAndLists(t *testing.T) {
	doc := Parse([]byte("> [quoted]: quoted.md\n\n- item\n\n    [listed]: listed.md \"Title\"\n\nUse [a][quoted] and [b][listed].\n"))
	want := []string{"definition quoted.md", "definition listed.md", "reference quoted.md", "reference listed.md"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestTitlesAndLinkTextAreNotLinks(t *testing.T) {
	doc := Parse([]byte(`[a](a.md "see [x][y] and https://title.example.org") [https://text.example.org/x](https://dest.example.org/y)`))
	want := []string{"inline a.md", "inline https://dest.example.org/y"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestHTMLAttributes(t *testing.T) {
	doc := Parse([]byte(`<div data-url="https://attr.example.org/z">x</div> <img src=unquoted.png?v=1 width=10>
<a name="one" id="Two"></a> <meta name="description" content="x"> <A HREF='#one'>up</A>`))
	want := []string{"html unquoted.png?v=1", "html #one"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if !doc.Anchors["one"] || !doc.Anchors["two"] || doc.Anchors["description"] {
		t.Fatalf("anchors = %v", doc.Anchors)
	}
}

func TestSubscriptsAreNotReferences(t *testing.T) {
	doc := Parse([]byte("Read matrix[0][1] and a[i][j], but not [this][missing].\n"))
	want := []string{"undefined missing"}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestNestedReferenceImage(t *testing.T) {
	doc := Parse([]byte("[![Build][badge]][ci] [![x][nope]][ci]\n\n[badge]: b.svg\n[ci]: https://ci.example.org/x\n"))
	want := []string{
		"reference https://ci.example.org/x", "reference b.svg",
		"reference https://ci.example.org/x", "undefined nope",
		"definition b.svg", "definition https://ci.example.org/x",
	}
	if got := dests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestTOMLFrontMatter(t *testing.T) {
	doc := Parse([]byte("+++\ntitle = \"https://toml.example.org\"\n+++\n# After\n"))
	if len(doc.Links) != 0 || !doc.Anchors["after"] {
		t.Fatalf("links %v, anchors %v", doc.Links, doc.Anchors)
	}
}

func TestSlugsLikeGitHub(t *testing.T) {
	cases := map[string]string{
		"The __init__ method":                  "the-init-method",
		"my_var and snake_case_name":           "my_var-and-snake_case_name",
		`Escaped \_under\_`:                    "escaped-_under_",
		"Tom &amp; Jerry":                      "tom--jerry",
		"`a&amp;b` code keeps entities":        "aampb-code-keeps-entities",
		"<https://x.org> autolink":             "httpsxorg-autolink",
		"🎉 Party":                              "-party",
		"1️⃣ One":                              "1️⃣-one",
		"C++ & C#":                             "c--c",
		"2.0.1 Release (2024-01-01)":           "201-release-2024-01-01",
		"[link](x.md) and **strong**!":         "link-and-strong",
		"Who's \"quoted\"? ¿Qué?":              "whos-quoted-qué",
		"Ref [text][label] link":               "ref-text-link",
		"<span id=\"x\">Inline</span> HTML":    "inline-html",
		"Unclosed `tick and [bracket":          "unclosed-tick-and-bracket",
		"Under_scores_ at _word_ edges_":       "under_scores_-at-word-edges_",
		"Tab\tinside":                          "tabinside",
		"Fullwidth＿connector":                  "fullwidth＿connector",
		"Wiki [[Page]] style":                  "wiki-page-style",
		"A & B &copy; &#169; &#xA9; &bogus; x": "a--b----bogus-x",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHeadingsOfEveryKind(t *testing.T) {
	doc := Parse([]byte(`> ## Quoted heading

First line
second line
===

- list item
---

| table |
---

<h1 align="center">
  My  <b>Project</b>
</h1>

## :tada: Release
## ![logo](logo.png) Setup
`))
	for _, a := range []string{"quoted-heading", "first-linesecond-line", "my-project", "tada-release", "-release", "-setup", "logo-setup"} {
		if !doc.Anchors[a] {
			t.Errorf("missing anchor %q", a)
		}
	}
	for _, a := range []string{"list-item", "table"} {
		if doc.Anchors[a] {
			t.Errorf("%q is not a heading", a)
		}
	}
}

func TestRepeatedHeadingsAreNumberedLikeGitHub(t *testing.T) {
	doc := Parse([]byte("# Foo\n# Foo\n# Foo-1\n# Foo\n"))
	for _, a := range []string{"foo", "foo-1", "foo-1-1", "foo-2"} {
		if !doc.Anchors[a] {
			t.Errorf("missing anchor %q in %v", a, doc.Anchors)
		}
	}
}

func BenchmarkParse(b *testing.B) {
	var src strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&src, "## Section %d\n\nSee [the guide](docs/guide.md#part-%d), ![logo](img/%d.png) and "+
			"https://example.org/page/%d. Use `code [x](y)` or [a ref][r%d].\n\n```\nhttps://code.example\n```\n\n"+
			"[r%d]: https://example.org/ref/%d\n\n", i, i, i, i, i, i, i)
	}
	data := []byte(src.String())
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for range b.N {
		Parse(data)
	}
}

func TestEmptyQuoteLines(t *testing.T) {
	doc := Parse([]byte("> Quote\n>\n> [x](a.md)\n>\n"))
	if got := dests(doc); !reflect.DeepEqual(got, []string{"inline a.md"}) {
		t.Fatalf("got %q", got)
	}
}

// FuzzParse checks that no input makes Parse panic and that every position it reports is in
// the document.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"# T\n[a](b.md) ![i](c.png) <https://x.org> [r][d]\n\n[d]: e.md \"t\"\n",
		"> ## Q\n>\n> ```\n> [x](y)\n",
		"- a\n\n      code\n\n  ```\n  [z](z)\n",
		"<h1 id=x>H</h1><a href='#x' name=y>",
		"`a\n\nb` <!-- c\n\n--> [d](<e f> (g))",
		"Setext\n===\n\n---\nfront: matter\n---\n",
		"\ufeff[^1]: https://x.org/a_(b). __init__ \\_x\\_ &amp;",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		doc := Parse([]byte(src))
		lines := strings.Count(strings.ReplaceAll(src, "\r\n", "\n"), "\n") + 1
		for _, l := range doc.Links {
			if l.Line < 1 || l.Line > lines || l.Col < 1 {
				t.Fatalf("link %+v outside the %d-line document", l, lines)
			}
		}
	})
}

// TestPathologicalInputsAreFast guards against quadratic scans: each of these took from one
// second to a minute and a half before brackets were paired in one pass, positions were
// counted incrementally, and searches for closing tags were bounded.
func TestPathologicalInputsAreFast(t *testing.T) {
	if testing.Short() {
		t.Skip("slow under -short")
	}
	cases := map[string]string{
		"unclosed brackets":          strings.Repeat("[a ", 30000),
		"closers before openers":     strings.Repeat("]", 50000) + strings.Repeat("[", 50000),
		"brackets in a heading":      "# " + strings.Repeat("[a ", 30000),
		"many links on one line":     strings.Repeat("[a](b) ", 30000),
		"many definitions":           strings.Repeat("[a]: b\n", 30000) + strings.Repeat("[a] ", 30000),
		"unclosed heading elements":  strings.Repeat("<h1>", 30000),
		"unclosed angle brackets":    strings.Repeat("<a", 30000),
		"angle brackets in heading":  "# " + strings.Repeat("<a", 30000),
		"entities in a heading":      "# " + strings.Repeat("&amp", 30000),
		"backtick runs":              strings.Repeat("`` x ` y ", 15000),
		"underscores in a heading":   "# " + strings.Repeat("_a_ ", 30000),
		"unclosed destinations":      strings.Repeat("[a](b", 30000),
		"unclosed angle destination": strings.Repeat("[a](<", 50000),
		"unclosed titles":            strings.Repeat("[a](b (", 50000),
		"unclosed links in heading":  "# " + strings.Repeat("[a](b", 30000),
	}
	for name, src := range cases {
		start := time.Now()
		Parse([]byte(src))
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s: %d bytes took %v", name, len(src), d)
		}
	}
}
