// Package markdown finds the links and anchors in a Markdown file.
//
// It is not a full CommonMark parser. It covers what link checking needs: inline links and
// images, reference links and their definitions, autolinks, bare URLs, href and src in inline
// HTML, and the anchors GitHub generates for headings. Front matter, fenced and indented code,
// inline code and HTML comments are skipped, so examples in code are never reported.
package markdown

import (
	"html"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind says how a link was written.
type Kind string

// The kinds of link Parse reports.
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
	// Anchors holds every fragment that leads somewhere in this file, lowercased: heading
	// slugs and explicit id or name attributes.
	Anchors map[string]bool
}

// Parse reads Markdown source and returns its links and anchors.
func Parse(src []byte) *Document {
	text := strings.ReplaceAll(string(src), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	masked := mask(text)
	p := &parser{orig: text, text: masked, lines: lineStarts(masked), refs: map[string]string{}}
	doc := &Document{Anchors: headingAnchors(text, masked)}

	p.definitions()
	p.inline()
	p.htmlTags(doc.Anchors)
	p.bare()

	doc.Links = p.links
	sort.SliceStable(doc.Links, func(i, j int) bool {
		a, b := doc.Links[i], doc.Links[j]
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	return doc
}

type parser struct {
	orig     string // the source, for columns
	text     string // the source with code and comments blanked out
	lines    []int
	refs     map[string]string // normalized label to destination
	brackets brackets
	dests    *destScanner
	cursor   struct{ line, at, col int } // the last position reported
	links    []Link
	consumed []span // byte ranges already read as a link or tag, so the bare-URL pass skips them
}

type span struct{ from, to int }

func (p *parser) add(dest string, kind Kind, at int) {
	line, col := p.position(at)
	p.links = append(p.links, Link{Dest: dest, Kind: kind, Line: line, Col: col})
}

// position turns a byte offset into a line and a column counted in characters of the original
// text, since masking turns each byte of a multi-byte character into its own space.
func (p *parser) position(at int) (int, int) {
	line := sort.Search(len(p.lines), func(i int) bool { return p.lines[i] > at }) - 1
	// Each pass reports links in order, so count on from the last position on the same line
	// instead of from the start of the line, which is slow on a long line full of links.
	c := &p.cursor
	if c.line != line || c.at > at || c.col == 0 {
		c.line, c.at, c.col = line, p.lines[line], 1
	}
	c.col += utf8.RuneCountInString(p.orig[c.at:at])
	c.at = at
	return line + 1, c.col
}

func (p *parser) consume(from, to int) { p.consumed = append(p.consumed, span{from, to}) }

// ---------------------------------------------------------------------------------------------
// Reference definitions

// definitionLine matches "[label]: dest", also inside block quotes and indented under a list
// item. Indented code is already blanked out, so indentation alone can't make a false match.
var definitionLine = regexp.MustCompile(`^[ \t]*(?:>[ \t]?)*[ \t]*\[((?:[^\]\\\n]|\\.)+)\]:[ \t]*\n?(?:[ \t]*>)*[ \t]*(<[^>\n]*>|\S+)`)

func (p *parser) definitions() {
	for _, start := range p.lines {
		// Only lines that start with "[", after indentation and quote markers, can hold one.
		rest := strings.TrimLeft(p.text[start:], " \t>")
		if !strings.HasPrefix(rest, "[") {
			continue
		}
		// A definition takes this line and, when the destination is on its own line, the next.
		end := len(p.text)
		if nl := strings.IndexByte(p.text[start:], '\n'); nl >= 0 {
			end = start + nl + 1
			if nl2 := strings.IndexByte(p.text[end:], '\n'); nl2 >= 0 {
				end += nl2
			} else {
				end = len(p.text)
			}
		}
		m := definitionLine.FindStringSubmatchIndex(p.text[start:end])
		if m == nil {
			continue
		}
		for i := range m {
			m[i] += start
		}
		label := p.text[m[2]:m[3]]
		if strings.HasPrefix(label, "^") { // footnote
			continue
		}
		dest := p.text[m[4]:m[5]]
		if strings.HasPrefix(dest, "<") {
			dest = dest[1 : len(dest)-1]
		}
		dest = cleanDest(dest)
		key := normalizeLabel(label)
		if _, seen := p.refs[key]; !seen { // the first definition wins
			p.refs[key] = dest
		}
		p.add(dest, Definition, m[4])
		p.consume(m[0], m[1])
	}
	// Blank the definitions out so their [label] is not read again as a shortcut link.
	b := []byte(p.text)
	for _, s := range p.consumed {
		blank(b, s.from, s.to)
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
	p.brackets = pairBrackets(t)
	p.dests = newDestScanner(t)
	// skip maps the start of a link's "(dest)" or "[label]" part to its end, so the loop reads
	// link text, where images can nest, but never a destination or title.
	skip := map[int]int{}
	for i := 0; i < len(t); i++ {
		if t[i] == '(' || t[i] == '[' {
			if end, ok := skip[i]; ok {
				i = end - 1
				continue
			}
		}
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
			p.bracket(t, i, skip)
		}
	}
}

// bracket reads what follows the '[' at i: an inline link or image, a full or collapsed
// reference, or a shortcut reference.
func (p *parser) bracket(t string, i int, skip map[int]int) {
	image := i > 0 && t[i-1] == '!' && (i < 2 || t[i-2] != '\\')
	start := i
	if image {
		start = i - 1
	}
	closeAt := p.brackets.match(i)
	if closeAt < 0 {
		return
	}
	label := t[i+1 : closeAt]
	if strings.HasPrefix(label, "^") {
		return // footnote
	}
	after := closeAt + 1
	if after < len(t) && t[after] == '(' {
		if end, dest, destAt, ok := p.dests.inlineDest(after); ok {
			kind := Inline
			if image {
				kind = Image
			}
			if dest != "" {
				p.add(cleanDest(dest), kind, destAt)
			}
			p.consume(start, end)
			skip[after] = end
			return
		}
	}
	if after < len(t) && t[after] == '[' {
		if end := p.brackets.match(after); end >= 0 {
			ref := t[after+1 : end]
			if strings.TrimSpace(ref) == "" {
				ref = label
			}
			p.reference(ref, start, t)
			p.consume(start, end+1)
			skip[after] = end + 1
			return
		}
	}
	// A shortcut reference [label] only counts when the label is defined; otherwise it is plain
	// text, such as a task list's [x].
	if dest, ok := p.refs[normalizeLabel(label)]; ok && !strings.Contains(label, "[") {
		p.add(dest, Reference, start)
		p.consume(start, closeAt+1)
	}
}

func (p *parser) reference(label string, at int, t string) {
	if dest, ok := p.refs[normalizeLabel(label)]; ok {
		p.add(dest, Reference, at)
		return
	}
	// matrix[0][1] or a[i][j] in prose is code that was not marked as code, not a reference.
	if at > 0 {
		if r, _ := utf8.DecodeLastRuneInString(t[:at]); r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return
		}
	}
	p.add(label, Undefined, at)
}

// brackets pairs each '[' with the ']' that closes it, by their offsets. Nesting and backslash
// escapes are respected, and a blank line, where a paragraph ends, leaves open brackets
// unpaired. Pairing them all in one pass keeps text full of stray brackets from taking
// quadratic time.
type brackets map[int]int

func pairBrackets(t string) brackets {
	pairs := brackets{}
	var open []int
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '\\':
			i++
		case '[':
			open = append(open, i)
		case ']':
			if n := len(open); n > 0 {
				pairs[open[n-1]] = i
				open = open[:n-1]
			}
		case '\n':
			if len(open) > 0 && i+1 < len(t) && strings.TrimSpace(lineAt(t, i+1)) == "" {
				open = open[:0]
			}
		}
	}
	return pairs
}

// match returns the offset of the ']' that closes the '[' at open, or -1.
func (b brackets) match(open int) int {
	if c, ok := b[open]; ok {
		return c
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

// destScanner reads the destinations and titles of inline links in one text. It remembers
// what it has scanned, so a long line of links that never close is still read in linear time
// instead of being scanned again from every '('.
type destScanner struct {
	t     string
	ends  map[int]int      // where a destination without angle brackets that starts here ends
	stops map[string][]int // offsets of the bytes that can end a title or an angle destination
}

func newDestScanner(t string) *destScanner {
	return &destScanner{t: t, ends: map[int]int{}, stops: map[string][]int{}}
}

// inlineDest parses "(dest "title")" starting at the '(' and returns the index just past ')'.
func (d *destScanner) inlineDest(open int) (end int, dest string, destAt int, ok bool) {
	t := d.t
	i := skipSpace(t, open+1)
	destAt = i
	if i < len(t) && t[i] == '<' {
		closeAt := d.next(">\n", false, i+1)
		if closeAt < 0 || t[closeAt] != '>' {
			return 0, "", 0, false
		}
		dest = t[i+1 : closeAt]
		destAt = i + 1
		i = closeAt + 1
	} else {
		j := d.destEnd(i)
		dest = t[i:j]
		i = j
	}
	i = skipSpace(t, i)
	if i < len(t) && (t[i] == '"' || t[i] == '\'' || t[i] == '(') {
		closer := t[i]
		if closer == '(' {
			closer = ')'
		}
		k := d.next(string(closer), true, i+1)
		if k < 0 {
			return 0, "", 0, false
		}
		i = skipSpace(t, k+1)
	}
	if i >= len(t) || t[i] != ')' {
		return 0, "", 0, false
	}
	return i + 1, dest, destAt, true
}

// destEnd returns where a destination without angle brackets that starts at i ends: at the
// first space, tab or newline, or at a ')' that closes no '(' after i. A '(' starts a nested
// scan, which is remembered by where it starts, so no part of the text is scanned twice.
func (d *destScanner) destEnd(i int) int {
	if e, ok := d.ends[i]; ok {
		return e
	}
	t := d.t
	var outer []int // the starts of the scans that a '(' interrupted, innermost last
	start, j := i, i
	for {
		nested := false
	scan:
		for j < len(t) {
			switch t[j] {
			case '\\':
				j = min(j+2, len(t))
			case ' ', '\t', '\n', ')':
				break scan
			case '(':
				if e, ok := d.ends[j+1]; ok {
					if e < len(t) && t[e] == ')' {
						j = e + 1
						continue
					}
					j = e
					break scan
				}
				outer = append(outer, start)
				start, j = j+1, j+1
				nested = true
				break scan
			default:
				j++
			}
		}
		if nested {
			continue
		}
		d.ends[start] = j
		if len(outer) == 0 {
			return j
		}
		start, outer = outer[len(outer)-1], outer[:len(outer)-1]
		if j < len(t) && t[j] == ')' {
			j++ // the nested '(' is closed, so the scan around it goes on
		}
	}
}

// next returns the first offset at or after from that holds one of the bytes in set, or -1.
// With escapes, a byte escaped with a backslash does not count. The offsets of each set are
// found in one pass, the first time the set is asked for.
func (d *destScanner) next(set string, escapes bool, from int) int {
	key := set
	if escapes {
		key = "\\" + set
	}
	stops, ok := d.stops[key]
	if !ok {
		stops = []int{}
		for k := 0; k < len(d.t); k++ {
			switch {
			case escapes && d.t[k] == '\\':
				k++
			case strings.IndexByte(set, d.t[k]) >= 0:
				stops = append(stops, k)
			}
		}
		d.stops[key] = stops
	}
	if k := sort.SearchInts(stops, from); k < len(stops) {
		return stops[k]
	}
	return -1
}

// skipSpace skips spaces, tabs and at most one newline.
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
	// An autolink holds no spaces, '<' or '>', so it ends at the first of them.
	stop := len(t)
	if i := strings.IndexAny(t[at+1:], " \t\n<>"); i >= 0 {
		stop = at + 1 + i + 1
	}
	m := autolinkRe.FindStringSubmatchIndex(t[at:stop])
	if m == nil {
		return 0, "", false
	}
	return at + m[1], t[at+m[2] : at+m[3]], true
}

// ---------------------------------------------------------------------------------------------
// Inline HTML

var (
	// htmlTag matches an opening tag; group 1 is its name.
	htmlTag = regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9-]*)(?:\s[^<>]*)?/?>|</[a-zA-Z][a-zA-Z0-9-]*\s*>`)
	// htmlAttr matches one attribute with a value; group 1 is its name and groups 2, 3 and 4
	// the double-quoted, single-quoted or unquoted value.
	htmlAttr = regexp.MustCompile(`\s([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>` + "`" + `]+))`)
)

// linkTags are the elements whose href or src attribute is a link worth checking.
var linkTags = map[string]bool{
	"a": true, "img": true, "source": true, "video": true, "audio": true, "iframe": true,
	"link": true, "script": true, "embed": true, "track": true,
}

// htmlTags reads href and src from link elements and id and name from any element, which are
// anchors. Every tag is consumed, so a URL in an attribute is not also read as a bare URL.
func (p *parser) htmlTags(anchors map[string]bool) {
	for _, tag := range htmlTag.FindAllStringSubmatchIndex(p.text, -1) {
		p.consume(tag[0], tag[1])
		if tag[2] < 0 {
			continue // a closing tag
		}
		name := strings.ToLower(p.text[tag[2]:tag[3]])
		body := p.text[tag[0]:tag[1]]
		for _, a := range htmlAttr.FindAllStringSubmatchIndex(body, -1) {
			from, to := a[4], a[5]
			for g := 6; from < 0 && g < len(a); g += 2 {
				from, to = a[g], a[g+1]
			}
			value := strings.TrimSpace(html.UnescapeString(body[from:to]))
			switch attr := strings.ToLower(body[a[2]:a[3]]); {
			case (attr == "href" || attr == "src") && linkTags[name] && value != "":
				p.add(cleanDest(body[from:to]), HTML, tag[0]+from)
			case attr == "id" || (attr == "name" && name != "meta"):
				if value != "" {
					anchors[strings.ToLower(value)] = true
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Bare URLs (GitHub's extended autolinks)

var bareURL = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)

func (p *parser) bare() {
	consumed := mergeSpans(p.consumed)
	inside := func(at int) bool {
		k := sort.Search(len(consumed), func(i int) bool { return consumed[i].to > at })
		return k < len(consumed) && consumed[k].from <= at
	}
	for _, m := range bareURL.FindAllStringIndex(p.text, -1) {
		if inside(m[0]) {
			continue
		}
		url := trimBare(p.text[m[0]:m[1]])
		if len(url) > len("https://") && !strings.HasSuffix(url, "://") {
			p.add(url, Bare, m[0])
		}
	}
}

// mergeSpans sorts spans and joins the ones that overlap, so a position can be looked up with
// a binary search.
func mergeSpans(in []span) []span {
	s := append([]span(nil), in...)
	sort.Slice(s, func(i, j int) bool { return s[i].from < s[j].from })
	var out []span
	for _, sp := range s {
		if n := len(out); n > 0 && sp.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, sp.to)
			continue
		}
		out = append(out, sp)
	}
	return out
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

// cleanDest removes backslash escapes and decodes entities, as CommonMark does for link
// destinations.
func cleanDest(d string) string {
	return html.UnescapeString(unescape(strings.TrimSpace(d)))
}

// unescape removes the backslash from each backslash-escaped ASCII punctuation character.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isASCIIPunct(s[i+1]) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isASCIIPunct(c byte) bool {
	return strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c) >= 0
}

func lineStarts(t string) []int {
	starts := make([]int, 1, strings.Count(t, "\n")+1)
	for i := strings.IndexByte(t, '\n'); i >= 0; {
		starts = append(starts, i+1)
		next := strings.IndexByte(t[i+1:], '\n')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return starts
}
