// Package markdown finds the links and anchors in a Markdown file.
//
// It is not a full CommonMark parser. It covers what link checking needs: inline links and
// images, reference links and their definitions, autolinks, bare URLs, href and src in inline
// HTML, and the anchors GitHub generates for headings. Fenced code, inline code, HTML comments
// and front matter are skipped, so examples in code are never reported.
package markdown

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Kind says how a link was written.
type Kind string

const (
	Inline     Kind = "inline"     // [text](dest)
	Image      Kind = "image"      // ![alt](src)
	Reference  Kind = "reference"  // [text][label], with the label's definition found
	Definition Kind = "definition" // [label]: dest
	Autolink   Kind = "autolink"   // <https://example.com>
	Bare       Kind = "bare"       // https://example.com in running text
	HTML       Kind = "html"       // <a href="..."> or <img src="...">
	Undefined  Kind = "undefined"  // [text][label] whose label has no definition
)

// Link is one link destination and where it was written.
type Link struct {
	Dest string
	Kind Kind
	Line int // 1-based
	Col  int // 1-based, in characters
}

// Document is what Parse found in one file.
type Document struct {
	Links []Link
	// Anchors holds every fragment that leads somewhere in this file: heading slugs and
	// explicit id or name attributes.
	Anchors map[string]bool
}

// Parse reads Markdown source and returns its links and anchors.
func Parse(src []byte) *Document {
	text := strings.ReplaceAll(string(src), "\r\n", "\n")
	masked := mask(text)
	p := &parser{text: masked, lines: lineStarts(masked), refs: map[string]refDef{}}
	doc := &Document{Anchors: headingAnchors(text, masked)}

	p.definitions()
	p.inline()
	p.htmlAttrs()
	p.bare()

	for _, m := range anchorAttr.FindAllStringSubmatch(masked, -1) {
		doc.Anchors[strings.ToLower(firstNonEmpty(m[2], m[3]))] = true
	}
	doc.Links = p.links
	sortLinks(doc.Links)
	return doc
}

type refDef struct {
	dest string
}

type parser struct {
	text     string
	lines    []int
	refs     map[string]refDef
	links    []Link
	consumed []span // byte ranges already read as a link, so the bare-URL pass skips them
}

type span struct{ from, to int }

func (p *parser) add(dest string, kind Kind, at int) {
	line, col := p.position(at)
	p.links = append(p.links, Link{Dest: dest, Kind: kind, Line: line, Col: col})
}

func (p *parser) position(at int) (int, int) {
	lo, hi := 0, len(p.lines)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if p.lines[mid] <= at {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo + 1, utf8.RuneCountInString(p.text[p.lines[lo]:at]) + 1
}

func (p *parser) consume(from, to int) { p.consumed = append(p.consumed, span{from, to}) }

func (p *parser) isConsumed(at int) bool {
	for _, s := range p.consumed {
		if at >= s.from && at < s.to {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------------------------
// Reference definitions

var definitionLine = regexp.MustCompile(`(?m)^ {0,3}\[([^\]\n]+)\]:[ \t]*\n?[ \t]*(<[^>\n]*>|\S+)`)

func (p *parser) definitions() {
	for _, m := range definitionLine.FindAllStringSubmatchIndex(p.text, -1) {
		label := p.text[m[2]:m[3]]
		if strings.HasPrefix(label, "^") { // footnote
			continue
		}
		dest := p.text[m[4]:m[5]]
		if strings.HasPrefix(dest, "<") {
			dest = dest[1 : len(dest)-1]
		}
		key := normalizeLabel(label)
		if _, seen := p.refs[key]; !seen { // the first definition wins
			p.refs[key] = refDef{dest: cleanDest(dest)}
		}
		p.add(cleanDest(dest), Definition, m[4])
		p.consume(m[0], m[1])
	}
	// Blank the definitions out so their [label] is not read again as a shortcut link.
	b := []byte(p.text)
	for _, s := range p.consumed {
		for i := s.from; i < s.to; i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	p.text = string(b)
}

func normalizeLabel(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// ---------------------------------------------------------------------------------------------
// Inline links, images, reference links and autolinks

func (p *parser) inline() {
	t := p.text
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '\\':
			i++
		case '<':
			if end, dest, ok := autolink(t, i); ok {
				if strings.Contains(dest, "://") || strings.HasPrefix(strings.ToLower(dest), "mailto:") {
					p.add(cleanDest(dest), Autolink, i+1)
				}
				p.consume(i, end)
				i = end - 1
			}
		case '[':
			image := i > 0 && t[i-1] == '!' && (i < 2 || t[i-2] != '\\')
			start := i
			if image {
				start = i - 1
			}
			closeAt := matchBracket(t, i)
			if closeAt < 0 {
				continue
			}
			label := t[i+1 : closeAt]
			if strings.HasPrefix(label, "^") {
				continue // footnote
			}
			after := closeAt + 1
			if after < len(t) && t[after] == '(' {
				if end, dest, destAt, ok := inlineDest(t, after); ok {
					kind := Inline
					if image {
						kind = Image
					}
					if dest != "" {
						p.add(cleanDest(dest), kind, destAt)
					}
					p.consume(after, end)
					// Keep scanning inside the link text: [![badge](img)](link) holds two links.
					continue
				}
			}
			if after < len(t) && t[after] == '[' {
				if end := matchBracket(t, after); end >= 0 {
					ref := t[after+1 : end]
					if strings.TrimSpace(ref) == "" {
						ref = label
					}
					p.reference(ref, start)
					p.consume(after, end+1)
					i = end
					continue
				}
			}
			// A shortcut reference [label] only counts when the label is defined; otherwise it
			// is plain text, such as a task list's [x].
			if def, ok := p.refs[normalizeLabel(label)]; ok && !strings.Contains(label, "[") {
				p.add(def.dest, Reference, start)
			}
		}
	}
}

func (p *parser) reference(label string, at int) {
	if def, ok := p.refs[normalizeLabel(label)]; ok {
		p.add(def.dest, Reference, at)
		return
	}
	p.add(label, Undefined, at)
}

// matchBracket returns the index of the ']' that closes the '[' at open, or -1. It allows nested
// brackets and escapes but stops at a blank line, where a paragraph ends.
func matchBracket(t string, open int) int {
	depth := 0
	for i := open; i < len(t); i++ {
		switch t[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		case '\n':
			if i+1 < len(t) && strings.TrimSpace(lineAt(t, i+1)) == "" {
				return -1
			}
		}
	}
	return -1
}

func lineAt(t string, start int) string {
	end := strings.IndexByte(t[start:], '\n')
	if end < 0 {
		return t[start:]
	}
	return t[start : start+end]
}

// inlineDest parses "(dest "title")" starting at the '(' and returns the index just past ')'.
func inlineDest(t string, open int) (end int, dest string, destAt int, ok bool) {
	i := skipSpace(t, open+1)
	destAt = i
	if i < len(t) && t[i] == '<' {
		closeAt := strings.IndexAny(t[i+1:], ">\n")
		if closeAt < 0 || t[i+1+closeAt] != '>' {
			return 0, "", 0, false
		}
		dest = t[i+1 : i+1+closeAt]
		destAt = i + 1
		i = i + 2 + closeAt
	} else {
		depth := 0
		j := i
		for ; j < len(t); j++ {
			c := t[j]
			if c == '\\' && j+1 < len(t) {
				j++
				continue
			}
			if c == ' ' || c == '\t' || c == '\n' {
				break
			}
			if c == '(' {
				depth++
			}
			if c == ')' {
				if depth == 0 {
					break
				}
				depth--
			}
		}
		dest = t[i:j]
		i = j
	}
	i = skipSpace(t, i)
	if i < len(t) && (t[i] == '"' || t[i] == '\'' || t[i] == '(') {
		closer := t[i]
		if closer == '(' {
			closer = ')'
		}
		k := i + 1
		for ; k < len(t) && t[k] != closer; k++ {
			if t[k] == '\\' {
				k++
			}
		}
		if k >= len(t) {
			return 0, "", 0, false
		}
		i = skipSpace(t, k+1)
	}
	if i >= len(t) || t[i] != ')' {
		return 0, "", 0, false
	}
	return i + 1, dest, destAt, true
}

func skipSpace(t string, i int) int {
	newlines := 0
	for i < len(t) && (t[i] == ' ' || t[i] == '\t' || t[i] == '\n') {
		if t[i] == '\n' {
			newlines++
			if newlines > 1 {
				break
			}
		}
		i++
	}
	return i
}

var autolinkRe = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9+.\-]{1,31}:[^\s<>]*|[a-zA-Z0-9.!#$%&'*+/=?^_{|}~\-]+@[a-zA-Z0-9](?:[a-zA-Z0-9\-.]*[a-zA-Z0-9])?)>`)

func autolink(t string, at int) (end int, dest string, ok bool) {
	m := autolinkRe.FindStringSubmatchIndex(t[at:])
	if m == nil {
		return 0, "", false
	}
	return at + m[1], t[at+m[2] : at+m[3]], true
}

// ---------------------------------------------------------------------------------------------
// Inline HTML

var (
	htmlTag  = regexp.MustCompile(`(?is)<(a|img|source|video|audio|iframe|link|script)\b[^>]*>`)
	htmlAttr = regexp.MustCompile(`(?is)\s(href|src)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	// Groups: 1 is the attribute name, 2 and 3 the double- or single-quoted value.
	anchorAttr = regexp.MustCompile(`(?is)<[a-z][a-z0-9]*\b[^>]*?\s(id|name)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func (p *parser) htmlAttrs() {
	for _, tag := range htmlTag.FindAllStringIndex(p.text, -1) {
		body := p.text[tag[0]:tag[1]]
		for _, a := range htmlAttr.FindAllStringSubmatchIndex(body, -1) {
			from, to := a[4], a[5]
			if from < 0 {
				from, to = a[6], a[7]
			}
			if dest := strings.TrimSpace(body[from:to]); dest != "" {
				p.add(cleanDest(dest), HTML, tag[0]+from)
			}
		}
		p.consume(tag[0], tag[1])
	}
}

// ---------------------------------------------------------------------------------------------
// Bare URLs (GitHub's extended autolinks)

var bareURL = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)

func (p *parser) bare() {
	for _, m := range bareURL.FindAllStringIndex(p.text, -1) {
		if p.isConsumed(m[0]) {
			continue
		}
		if m[0] > 0 && (p.text[m[0]-1] == '(' || p.text[m[0]-1] == '<') && p.isConsumed(m[0]-1) {
			continue
		}
		url := trimBare(p.text[m[0]:m[1]])
		if strings.Count(url, "/") >= 2 && len(url) > len("https://") {
			p.add(url, Bare, m[0])
		}
	}
}

// trimBare drops trailing punctuation the way GitHub does: "see https://x.dev/a." links x.dev/a,
// and a closing parenthesis is kept only when it has an opening partner in the URL.
func trimBare(u string) string {
	for len(u) > 0 {
		last := u[len(u)-1]
		switch {
		case strings.IndexByte("?!.,:*_~;'\"", last) >= 0:
			u = u[:len(u)-1]
		case last == ')' && strings.Count(u, ")") > strings.Count(u, "("):
			u = u[:len(u)-1]
		case last == ']' && strings.Count(u, "]") > strings.Count(u, "["):
			u = u[:len(u)-1]
		default:
			return u
		}
	}
	return u
}

// ---------------------------------------------------------------------------------------------
// Helpers

func cleanDest(d string) string {
	d = strings.TrimSpace(d)
	var b strings.Builder
	for i := 0; i < len(d); i++ {
		if d[i] == '\\' && i+1 < len(d) && strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", d[i+1]) >= 0 {
			i++
		}
		b.WriteByte(d[i])
	}
	return html.UnescapeString(b.String())
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func lineStarts(t string) []int {
	starts := []int{0}
	for i := 0; i < len(t); i++ {
		if t[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func sortLinks(links []Link) {
	// Insertion sort keeps equal positions in the order they were found, and lists are short.
	for i := 1; i < len(links); i++ {
		for j := i; j > 0 && before(links[j], links[j-1]); j-- {
			links[j], links[j-1] = links[j-1], links[j]
		}
	}
}

func before(a, b Link) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Col < b.Col
}
