package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("DOCS_TOKEN", "s3cret")
	path := filepath.Join(t.TempDir(), FileName)
	os.WriteFile(path, []byte(`{
  "ignore": ["^https://localhost", "linkedin\\.com"],
  "exclude": ["CHANGELOG.md"],
  "timeout": "5s",
  "retries": 0,
  "headers": {"docs.example.org": {"Authorization": "Bearer ${DOCS_TOKEN}", "X-Price": "$5"}},
  "accept": [999],
  "anchors": false,
  "cacheTTL": "12h"
}`), 0o644)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Timeout) != 5*time.Second || time.Duration(c.CacheTTL) != 12*time.Hour {
		t.Errorf("durations: %v %v", c.Timeout, c.CacheTTL)
	}
	if c.Retries == nil || *c.Retries != 0 || c.Anchors == nil || *c.Anchors {
		t.Errorf("pointers: %v %v", c.Retries, c.Anchors)
	}
	h := c.Headers["docs.example.org"]
	if h["Authorization"] != "Bearer s3cret" || h["X-Price"] != "$5" {
		t.Errorf("headers: %v", h)
	}
}

func TestLoadRejectsMistakes(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"unknown field": `{"ignores": []}`,
		"bad duration":  `{"timeout": 10}`,
		"bad regexp":    `{"ignore": ["("]}`,
		"not json":      `ignore: x`,
		"negative":      `{"perHost": -1}`,
		"retries":       `{"retries": -1}`,
		"duration":      `{"cacheTTL": "-1h"}`,
		"status":        `{"accept": [42]}`,
		"header host":   `{"headers": {"https://api.github.com": {"A": "b"}}}`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_"))
		os.WriteFile(path, []byte(body), 0o644)
		if _, err := Load(path); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"CHANGELOG.md", "CHANGELOG.md", true},
		{"CHANGELOG.md", "packages/a/CHANGELOG.md", true},
		{"CHANGELOG.md", "CHANGELOG.md.bak", false},
		{"docs/archive/**", "docs/archive/2019/old.md", true},
		{"docs/archive/**", "docs/archived.md", false},
		{"docs/*.md", "docs/a.md", true},
		{"docs/*.md", "docs/sub/a.md", false},
		{"**/drafts/*.md", "drafts/a.md", true},
		{"**/drafts/*.md", "x/y/drafts/a.md", true},
		{"node_modules", "web/node_modules/pkg/README.md", true},
		{"/README.md", "README.md", true},
		{"/README.md", "sub/README.md", false},
		{"v?.md", "v1.md", true},
	}
	for _, c := range cases {
		g, err := CompileGlob(c.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.Match(c.path); got != c.want {
			t.Errorf("%q matching %q = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}
