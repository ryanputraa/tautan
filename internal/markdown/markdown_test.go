package markdown

import (
	"reflect"
	"testing"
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
		"setext-heading", "second-one", "custom-spot", "legacy", "qa-whats-new",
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
		"![icon](i.png) Setup":    "icon-setup",
		"<em>Bold</em> move":      "bold-move",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}
