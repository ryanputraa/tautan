package check

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, root, rel, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocal(t *testing.T) {
	root := t.TempDir()
	readme := write(t, root, "README.md", "# Project\n## Install\n## Über uns\n")
	write(t, root, "docs/guide.md", "# Guide\n## Quick start\n<a name=\"legacy-anchor\"></a>\n")
	write(t, root, "docs/my file.md", "# Spaces\n")
	write(t, root, "docs/api/README.md", "# API\n## Auth\n")
	write(t, root, "docs/lower/readme.md", "# Lower\n")
	write(t, root, "src/main.go", "package main\n")
	nested := write(t, root, "docs/deep/page.md", "")
	l := &Local{Root: root, Anchors: true}

	cases := []struct {
		from, dest  string
		status      Status
		reason, fix string
	}{
		{readme, "docs/guide.md", OK, "", ""},
		{readme, "./docs/guide.md#quick-start", OK, "", ""},
		{readme, "docs/guide.md#Quick-Start", OK, "", ""},
		{readme, "docs/guide.md#legacy-anchor", OK, "", ""},
		{readme, "docs/guide.md#missing", Broken, "no heading or anchor #missing in docs/guide.md", ""},
		{readme, "docs/guide.md#quick-strat", Broken, "no heading or anchor #quick-strat in docs/guide.md", "docs/guide.md#quick-start"},
		{readme, "#install", OK, "", ""},
		{readme, "#user-content-install", OK, "", ""},
		{readme, "#%C3%BCber-uns", OK, "", ""},
		{readme, "#instal", Broken, "no heading or anchor #instal in README.md", "#install"},
		{readme, "#nope", Broken, "no heading or anchor #nope in README.md", ""},
		{readme, "docs/my%20file.md", OK, "", ""},
		{readme, "docs/missing.md", Broken, "file not found: docs/missing.md", ""},
		{readme, "docs/guid.md#install", Broken, "file not found: docs/guid.md", "docs/guide.md#install"},
		{readme, "nowhere/guide.md", Broken, "file not found: nowhere/guide.md", ""},
		{readme, "/docs/guide.md?plain=1#guide", OK, "", ""},
		{readme, "docs/api", OK, "", ""},
		{readme, "docs/api/#auth", OK, "", ""},
		{readme, "docs/api/#nope", Broken, "no heading or anchor #nope in docs/api/README.md", ""},
		{readme, "docs/lower#lower", OK, "", ""},
		{readme, "src/main.go#L3-L5", OK, "", ""},
		{readme, "src/main.go#L3C2-L5C10", OK, "", ""},
		{readme, "docs/Guide.md", Broken, "wrong letter case", "docs/guide.md"},
		{readme, "Docs/guide.md#install", Broken, "wrong letter case", "docs/guide.md#install"},
		{readme, "/DOCS/API/", Broken, "wrong letter case", "/docs/api/"},
		{nested, "../../readme.md", Broken, "wrong letter case", "../../README.md"},
		{nested, "../guide.md#quick-start", OK, "", ""},
		{nested, "/README.md#install", OK, "", ""},
	}
	for _, c := range cases {
		got := l.Check(c.from, c.dest)
		if got.Status != c.status || got.Reason != c.reason || got.Fix != c.fix {
			t.Errorf("%s: got %s %q fix %q, want %s %q fix %q", c.dest, got.Status, got.Reason, got.Fix, c.status, c.reason, c.fix)
		}
	}

	l.Anchors = false
	if got := l.Check(readme, "docs/guide.md#missing"); got.Status != OK {
		t.Errorf("with anchors off, got %+v", got)
	}
}

func TestClosest(t *testing.T) {
	names := []string{"install", "installation", "usage", "getting-started", "faq"}
	cases := map[string]string{
		"instal":        "install",
		"getting-start": "getting-started",
		"get-started":   "getting-started",
		"use":           "",
		"configuration": "",
		"fa":            "faq",
		"install-guide": "install",
	}
	for in, want := range cases {
		if got := closest(in, names); got != want {
			t.Errorf("closest(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	root := t.TempDir()
	if got := DisplayPath(root, filepath.Join(root, "docs", "a.md")); got != "docs/a.md" {
		t.Errorf("inside: %q", got)
	}
	outside := filepath.Join(filepath.Dir(root), "elsewhere.md")
	if got := DisplayPath(root, outside); got != filepath.ToSlash(outside) {
		t.Errorf("outside: %q", got)
	}
}
