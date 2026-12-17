package check

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/ryanputraa/ferret/internal/markdown"
)

// Local checks links to files in the repository and to headings in them.
type Local struct {
	// Root is where links that start with "/" are resolved from, usually the repository root.
	Root string
	// Anchors turns fragment checks on: [x](guide.md#install) needs a heading "Install".
	Anchors bool

	mu      sync.Mutex
	anchors map[string]map[string]bool // by file
	dirs    map[string][]string        // directory listings, by directory
}

// githubLine matches GitHub's line fragments such as #L10, #L10-L20 or #L10C5-L12C3, which
// are not headings.
var githubLine = regexp.MustCompile(`^L\d+(C\d+)?(-L\d+(C\d+)?)?$`)

// markupExt lists the files whose anchors can be checked.
var markupExt = map[string]bool{".md": true, ".markdown": true, ".mdx": true, ".html": true, ".htm": true}

// Check resolves dest as written in the file at from.
func (l *Local) Check(from, dest string) Result {
	pathPart, fragment, _ := strings.Cut(dest, "#")
	pathPart, _, _ = strings.Cut(pathPart, "?")
	if p, err := url.PathUnescape(pathPart); err == nil {
		pathPart = p
	}

	target := from
	if pathPart != "" {
		dir := filepath.Dir(from)
		if strings.HasPrefix(pathPart, "/") {
			dir = l.root()
		}
		fixed, exact, found := l.resolve(dir, pathPart)
		switch {
		case !found:
			res := Result{Status: Broken, Reason: "file not found: " + l.display(filepath.Join(dir, filepath.FromSlash(pathPart)))}
			if fixed != pathPart {
				res.Fix = withFragment(fixed, fragment)
			}
			return res
		case !exact:
			return Result{Status: Broken, Reason: "wrong letter case", Fix: withFragment(fixed, fragment)}
		}
		target = filepath.Join(dir, filepath.FromSlash(fixed))
		info, err := os.Stat(target)
		if err != nil {
			return Result{Status: Broken, Reason: "file not found: " + l.display(target)}
		}
		if info.IsDir() {
			readme := findReadme(target)
			if fragment == "" || readme == "" {
				return Result{Status: OK}
			}
			target = readme
		}
	}

	if fragment == "" || !l.Anchors {
		return Result{Status: OK}
	}
	return l.checkFragment(target, pathPart, fragment)
}

func withFragment(path, fragment string) string {
	if fragment == "" {
		return path
	}
	return path + "#" + fragment
}

// resolve follows a link's path from dir one part at a time, the way a case-sensitive file
// system such as GitHub's would. It returns the path with each part spelled as it is on disk,
// whether every part was already spelled that way, and whether the target exists. When only
// the last part is missing, the path names the closest file there instead, as a suggestion.
func (l *Local) resolve(dir, link string) (fixed string, exact, found bool) {
	parts := strings.Split(link, "/")
	cur := dir
	if strings.HasPrefix(link, "/") {
		parts = parts[1:]
	}
	exact = true
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			cur = filepath.Join(cur, part)
			continue
		}
		names, ok := l.list(cur)
		if !ok {
			// The directory can't be listed, so its letter case can't be compared.
			cur = filepath.Join(cur, part)
			continue
		}
		name, match := matchName(names, part)
		switch match {
		case nameMissing:
			if near := closest(part, names); near != "" && i == len(parts)-1 {
				parts[i] = near
				return strings.Join(withRoot(link, parts), "/"), false, false
			}
			return link, false, false
		case nameOtherCase:
			exact = false
			parts[i] = name
		}
		cur = filepath.Join(cur, name)
	}
	if _, err := os.Stat(cur); err != nil {
		return link, exact, false
	}
	return strings.Join(withRoot(link, parts), "/"), exact, true
}

func withRoot(link string, parts []string) []string {
	if strings.HasPrefix(link, "/") {
		return append([]string{""}, parts...)
	}
	return parts
}

type nameMatch int

const (
	nameExact nameMatch = iota
	nameOtherCase
	nameMissing
)

// matchName finds part among a directory's names, letter for letter or ignoring case. On
// macOS and Windows a link to "Readme.md" opens README.md, and then 404s on GitHub.
func matchName(names []string, part string) (string, nameMatch) {
	i := sort.SearchStrings(names, part)
	if i < len(names) && names[i] == part {
		return part, nameExact
	}
	for _, n := range names {
		if strings.EqualFold(n, part) {
			return n, nameOtherCase
		}
	}
	return part, nameMissing
}

// list returns the sorted names in a directory, read once per run.
func (l *Local) list(dir string) ([]string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if names, ok := l.dirs[dir]; ok {
		return names, names != nil
	}
	if l.dirs == nil {
		l.dirs = map[string][]string{}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		l.dirs[dir] = nil
		return nil, false
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	sort.Strings(names)
	l.dirs[dir] = names
	return names, true
}

func (l *Local) checkFragment(file, pathPart, fragment string) Result {
	if !markupExt[strings.ToLower(filepath.Ext(file))] {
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
	want := strings.ToLower(fragment)
	// GitHub prefixes the ids it renders with "user-content-"; links may use either form.
	if anchors[want] || anchors[strings.TrimPrefix(want, "user-content-")] {
		return Result{Status: OK}
	}
	res := Result{Status: Broken, Reason: fmt.Sprintf("no heading or anchor #%s in %s", fragment, l.display(file))}
	names := make([]string, 0, len(anchors))
	for a := range anchors {
		names = append(names, a)
	}
	sort.Strings(names)
	if near := closest(want, names); near != "" {
		res.Fix = withFragment(pathPart, near)
	}
	return res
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
	return DisplayPath(l.root(), path)
}

// DisplayPath shows path relative to root when it is inside it, with forward slashes.
func DisplayPath(root, path string) string {
	absRoot, err1 := filepath.Abs(root)
	absPath, err2 := filepath.Abs(path)
	if err1 == nil && err2 == nil {
		if rel, err := filepath.Rel(absRoot, absPath); err == nil && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(path)
}

// findReadme returns the file GitHub shows for a directory, or "".
func findReadme(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, want := range []string{"readme.md", "readme.markdown", "readme.mdx", "index.md"} {
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(e.Name(), want) {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return ""
}
