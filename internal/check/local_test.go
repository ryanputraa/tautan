package check

import (
	"os"
	"path/filepath"
	"strings"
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
	readme := write(t, root, "README.md", "# Project\n## Install\n")
	write(t, root, "docs/guide.md", "# Guide\n## Quick start\n<a name=\"legacy-anchor\"></a>\n")
	write(t, root, "docs/my file.md", "# Spaces\n")
	write(t, root, "docs/api/README.md", "# API\n## Auth\n")
	write(t, root, "src/main.go", "package main\n")
	l := &Local{Root: root, Anchors: true}

	cases := []struct {
		dest   string
		status Status
		reason string
	}{
		{"docs/guide.md", OK, ""},
		{"./docs/guide.md#quick-start", OK, ""},
		{"docs/guide.md#Quick-Start", OK, ""},
		{"docs/guide.md#legacy-anchor", OK, ""},
		{"docs/guide.md#missing", Broken, "no heading or anchor #missing in docs/guide.md"},
		{"#install", OK, ""},
		{"#nope", Broken, "no heading or anchor #nope in README.md"},
		{"docs/my%20file.md", OK, ""},
		{"docs/missing.md", Broken, "file not found: docs/missing.md"},
		{"/docs/guide.md?plain=1#guide", OK, ""},
		{"docs/api", OK, ""},
		{"docs/api/#auth", OK, ""},
		{"docs/api/#nope", Broken, "no heading or anchor #nope in docs/api/README.md"},
		{"src/main.go#L3-L5", OK, ""},
		{"docs/Guide.md", Broken, "wrong letter case: the file is guide.md"},
	}
	for _, c := range cases {
		got := l.Check(readme, c.dest)
		if got.Status != c.status || got.Reason != c.reason {
			// A case-sensitive file system cannot find docs/Guide.md at all, which is also right.
			if c.dest == "docs/Guide.md" && got.Status == Broken && strings.HasPrefix(got.Reason, "file not found") {
				continue
			}
			t.Errorf("%s: got %s %q, want %s %q", c.dest, got.Status, got.Reason, c.status, c.reason)
		}
	}

	l.Anchors = false
	if got := l.Check(readme, "docs/guide.md#missing"); got.Status != OK {
		t.Errorf("with anchors off, got %+v", got)
	}
}
