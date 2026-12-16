package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ryanputraa/tautan/internal/check"
)

var sample = []Finding{
	{File: "b.md", Line: 2, Col: 1, Dest: "https://x.dev/a,b", Result: check.Result{Status: check.Broken, Code: 404, Reason: "404 Not Found"}},
	{File: "a.md", Line: 9, Col: 4, Dest: "https://y.dev", Result: check.Result{Status: check.Warning, Reason: "moved permanently, update the link", RedirectedTo: "https://y.dev/new"}},
	{File: "a.md", Line: 1, Col: 1, Dest: "ok.md", Result: check.Result{Status: check.OK}},
	{File: "a.md", Line: 3, Col: 1, Dest: "mailto:x", Result: check.Result{Status: check.Skipped}},
	{File: "a.md", Line: 4, Col: 1, Dest: "https://z.dev", Result: check.Result{Status: check.OK, Cached: true}},
}

func TestSummary(t *testing.T) {
	s := Summarize(sample, 2)
	want := Summary{Files: 2, Links: 5, Web: 3, Local: 1, Broken: 1, Warnings: 1, Skipped: 1, Cached: 1}
	if s != want {
		t.Fatalf("got %+v", s)
	}
	if got := SummaryLine(s); got != "Checked 4 links in 2 files: 1 broken, 1 warning. (1 skipped, 1 from the cache)" {
		t.Fatalf("line: %q", got)
	}
	if got := SummaryLine(Summary{Files: 1, Links: 1}); got != "Checked 1 link in 1 file: all good." {
		t.Fatalf("singular: %q", got)
	}
	if got := SummaryLine(Summary{Files: 1, Links: 3, Cached: 2}); got != "Checked 3 links in 1 file: all good. (2 from the cache)" {
		t.Fatalf("singular: %q", got)
	}
}

func TestTextGroupsByFile(t *testing.T) {
	var b bytes.Buffer
	Text(&b, sample, Summarize(sample, 2), false)
	want := "a.md\n" +
		"  9:4      ! https://y.dev  moved permanently, update the link → https://y.dev/new\n\n" +
		"b.md\n" +
		"  2:1      ✗ https://x.dev/a,b  404 Not Found\n\n" +
		"Checked 4 links in 2 files: 1 broken, 1 warning. (1 skipped, 1 from the cache)\n"
	if b.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	Text(&b, sample, Summarize(sample, 2), true)
	if !strings.Contains(b.String(), "\x1b[31m✗\x1b[0m") {
		t.Fatalf("no color: %q", b.String())
	}
}

func TestGitHubEscaping(t *testing.T) {
	var b bytes.Buffer
	findings := []Finding{{File: "dir,odd:name.md", Line: 7, Col: 2, Dest: "https://x.dev/100%",
		Result: check.Result{Status: check.Broken, Reason: "line1\nline2"}}}
	GitHub(&b, findings, Summarize(findings, 1))
	want := "::error file=dir%2Codd%3Aname.md,line=7,col=2,title=Broken link::https://x.dev/100%25: line1%0Aline2\n"
	if !strings.HasPrefix(b.String(), want) {
		t.Fatalf("got %q", b.String())
	}
}

func TestMarkdownTable(t *testing.T) {
	var b bytes.Buffer
	Markdown(&b, sample, Summarize(sample, 2))
	if !strings.Contains(b.String(), "| ⚠️ | `a.md:9:4` | `https://y.dev` |") ||
		!strings.Contains(b.String(), "| ❌ | `b.md:2:1` | `https://x.dev/a,b` | 404 Not Found |") {
		t.Fatalf("got:\n%s", b.String())
	}

	b.Reset()
	clean := []Finding{{File: "a.md", Dest: "ok.md", Result: check.Result{Status: check.OK}}}
	Markdown(&b, clean, Summarize(clean, 1))
	if strings.Contains(b.String(), "|") {
		t.Fatalf("table for a clean run:\n%s", b.String())
	}
}

func TestMarkdownCellsAreSafe(t *testing.T) {
	var b bytes.Buffer
	findings := []Finding{{File: "a.md", Line: 1, Col: 1, Dest: "x`y|<b>z</b>",
		Result: check.Result{Status: check.Broken, Reason: "bad | reason", Fix: "#fix"}}}
	Markdown(&b, findings, Summarize(findings, 1))
	if !strings.Contains(b.String(), "| ``x`y\\|<b>z</b>`` | bad \\| reason (did you mean #fix?) |") {
		t.Fatalf("got:\n%s", b.String())
	}
}
