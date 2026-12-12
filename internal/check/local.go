package check

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ryanputraa/tautan/internal/markdown"
)

// Local checks links to files in the repository and to headings in them.
type Local struct {
	// Root is where links that start with "/" are resolved from, usually the repository root.
	Root string
	// Anchors turns fragment checks on: [x](guide.md#install) needs a heading "Install".
	Anchors bool

	mu      sync.Mutex
	anchors map[string]map[string]bool
}

// githubLine matches GitHub's line fragments such as #L10 or #L10-L20, which are not headings.
var githubLine = regexp.MustCompile(`^L\d+(-L\d+)?$`)

// Check resolves dest as written in the file at from.
func (l *Local) Check(from, dest string) Result {
	pathPart, fragment, _ := strings.Cut(dest, "#")
	pathPart, _, _ = strings.Cut(pathPart, "?")
	if p, err := url.PathUnescape(pathPart); err == nil {
		pathPart = p
	}

	target := from
	if pathPart != "" {
		if strings.HasPrefix(pathPart, "/") {
			target = filepath.Join(l.root(), filepath.FromSlash(pathPart))
		} else {
			target = filepath.Join(filepath.Dir(from), filepath.FromSlash(pathPart))
		}
		info, err := os.Stat(target)
		if err != nil {
			return Result{Status: Broken, Reason: "file not found: " + l.display(target)}
		}
		if actual, ok := exactName(target); !ok {
			return Result{Status: Broken, Reason: fmt.Sprintf("wrong letter case: the file is %s", actual)}
		}
		if info.IsDir() {
			if fragment == "" {
				return Result{Status: OK}
			}
			readme := findReadme(target)
			if readme == "" {
				return Result{Status: OK}
			}
			target = readme
		}
	}

	if fragment == "" || !l.Anchors {
		return Result{Status: OK}
	}
	return l.checkFragment(target, fragment)
}

func (l *Local) checkFragment(file, fragment string) Result {
	ext := strings.ToLower(filepath.Ext(file))
	switch ext {
	case ".md", ".markdown", ".mdx", ".html", ".htm":
	default:
		return Result{Status: OK} // #L10 on a source file and the like: nothing to check
	}
	if githubLine.MatchString(fragment) {
		return Result{Status: OK}
	}
	if f, err := url.PathUnescape(fragment); err == nil {
		fragment = f
	}
	anchors, err := l.anchorsOf(file)
	if err != nil {
		return Result{Status: Broken, Reason: "cannot read " + l.display(file)}
	}
	if anchors[strings.ToLower(fragment)] {
		return Result{Status: OK}
	}
	return Result{Status: Broken, Reason: fmt.Sprintf("no heading or anchor #%s in %s", fragment, l.display(file))}
}

func (l *Local) anchorsOf(file string) (map[string]bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a, ok := l.anchors[file]; ok {
		return a, nil
	}
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if l.anchors == nil {
		l.anchors = map[string]map[string]bool{}
	}
	a := markdown.Parse(src).Anchors
	l.anchors[file] = a
	return a, nil
}

// SetAnchors records the anchors of a file that was already parsed, so it is not read twice.
func (l *Local) SetAnchors(file string, anchors map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.anchors == nil {
		l.anchors = map[string]map[string]bool{}
	}
	l.anchors[file] = anchors
}

func (l *Local) root() string {
	if l.Root == "" {
		return "."
	}
	return l.Root
}

func (l *Local) display(path string) string {
	if rel, err := filepath.Rel(l.root(), path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

// exactName reports whether the last part of path matches the name on disk letter for letter.
// On macOS and Windows a link to "Readme.md" opens README.md locally and then 404s on GitHub.
func exactName(path string) (string, bool) {
	dir, name := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name, true
	}
	for _, e := range entries {
		if e.Name() == name {
			return name, true
		}
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), name) {
			return e.Name(), false
		}
	}
	return name, true
}

func findReadme(dir string) string {
	for _, name := range []string{"README.md", "readme.md", "Readme.md", "README.markdown", "index.md"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
