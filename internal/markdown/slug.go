package markdown

import (
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	atxHeading   = regexp.MustCompile(`^(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	setextMarker = regexp.MustCompile(`^(=+|-+)[ \t]*$`)
	htmlHeading  = regexp.MustCompile(`(?is)^<h([1-6])(?:\s[^>]*)?>(.*?)</h[1-6]\s*>`)
	anyTag       = regexp.MustCompile(`(?s)<!--.*?-->|</?[a-zA-Z][^>]*>`)
	oneTag       = regexp.MustCompile(`^</?[a-zA-Z][^<>]*>$`)
	entity       = regexp.MustCompile(`^&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[a-zA-Z][a-zA-Z0-9]{1,31});`)
	shortcode    = regexp.MustCompile(`:[a-z0-9_+-]+:`)
)

// heading is the raw Markdown or HTML of one heading and where it starts.
type heading struct {
	at   int
	text string
	html bool // text is the inside of an <h1>..<h6> element, not Markdown
}

// headingAnchors returns the anchor of every heading, as GitHub generates them: ATX and setext
// headings, also inside block quotes, and <h1> to <h6> elements. It reads the original text for
// the heading words and the masked text to skip headings inside code and comments.
func headingAnchors(text, masked string) map[string]bool {
	headings := append(markdownHeadings(text, masked), htmlHeadings(text, masked)...)
	sort.SliceStable(headings, func(i, j int) bool { return headings[i].at < headings[j].at })

	anchors := map[string]bool{}
	slugs := slugger{}
	for _, h := range headings {
		var plain string
		if h.html {
			plain = strings.Join(strings.Fields(html.UnescapeString(anyTag.ReplaceAllString(h.text, ""))), " ")
		} else {
			plain = headingText(h.text, false)
		}
		if s := slugs.slug(plain); s != "" {
			anchors[s] = true
		}
		if h.html {
			continue
		}
		// Variants GitHub has been seen to produce, accepted so a link is not wrongly reported:
		// an emoji :shortcode: written out or left out, and an image's alt text kept.
		for _, alt := range []string{shortcode.ReplaceAllString(plain, ""), headingText(h.text, true)} {
			if s := slugify(alt); s != "" {
				anchors[s] = true
			}
		}
	}
	return anchors
}

// htmlHeadings finds <h1> to <h6> elements. Each opening tag is matched against the text up to
// the next closing tag only, so unclosed tags can't make the search quadratic.
func htmlHeadings(text, masked string) []heading {
	var out []heading
	var closes []int // where each closing tag ends
	for i := strings.Index(masked, "</"); i >= 0; {
		if isHeadingTag(masked[i+2:]) {
			if end := strings.IndexByte(masked[i:], '>'); end >= 0 {
				closes = append(closes, i+end+1)
			}
		}
		next := strings.Index(masked[i+2:], "</")
		if next < 0 {
			break
		}
		i += 2 + next
	}
	for i := strings.IndexByte(masked, '<'); i >= 0; {
		if isHeadingTag(masked[i+1:]) {
			k := sort.SearchInts(closes, i+1)
			if k < len(closes) {
				if m := htmlHeading.FindStringSubmatchIndex(masked[i:closes[k]]); m != nil {
					out = append(out, heading{at: i, text: text[i+m[4] : i+m[5]], html: true})
				}
			}
		}
		next := strings.IndexByte(masked[i+1:], '<')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return out
}

// isHeadingTag reports whether s starts with a heading tag name, h1 to h6.
func isHeadingTag(s string) bool {
	return len(s) >= 2 && (s[0] == 'h' || s[0] == 'H') && s[1] >= '1' && s[1] <= '6'
}

// markdownHeadings finds ATX headings ("## Title") and setext headings (a paragraph underlined
// with === or ---).
func markdownHeadings(text, masked string) []heading {
	orig, hidden := splitLines(text), splitLines(masked)
	var (
		out       []heading
		para      []string // the lines of the paragraph a setext underline would turn into a heading
		paraAt    int
		notInPara bool // the current block is a list item, table or HTML, never a setext heading
	)
	for n := 0; n < orig.len(); n++ {
		if strings.TrimSpace(hidden.at(n)) == "" { // blank, or code, or a comment
			para, notInPara = nil, false
			continue
		}
		_, content := splitQuote(orig.at(n))
		indent, rest := measureIndent(content)
		if indent <= 3 && rest != "" && (rest[0] == '#' || rest[0] == '=' || rest[0] == '-') {
			if m := atxHeading.FindStringSubmatch(rest); m != nil {
				out = append(out, heading{at: orig.starts[n], text: m[2]})
				para, notInPara = nil, false
				continue
			}
			if setextMarker.MatchString(rest) && len(para) > 0 {
				out = append(out, heading{at: paraAt, text: strings.Join(para, "\n")})
				para = nil
				continue
			}
		}
		if notInPara || (len(para) == 0 && startsOtherBlock(rest, indent)) {
			para, notInPara = nil, true
			continue
		}
		if len(para) == 0 {
			paraAt = orig.starts[n]
		}
		para = append(para, strings.TrimSpace(rest))
	}
	return out
}

// startsOtherBlock reports whether a line starts a block that a setext underline can't turn
// into a heading: a list item, a table row, a thematic break or an HTML block.
func startsOtherBlock(rest string, indent int) bool {
	if indent > 3 || isThematicBreak(rest) || strings.HasPrefix(rest, "|") {
		return true
	}
	if item, _ := listMarker(rest); item {
		return true
	}
	return strings.HasPrefix(rest, "<") && strings.HasSuffix(strings.TrimSpace(rest), ">")
}

// Slug turns the Markdown of a heading into the anchor GitHub gives it: the heading is reduced
// to the text it shows, lowercased, stripped of punctuation, and each space becomes a hyphen.
func Slug(heading string) string { return slugify(headingText(strings.TrimSpace(heading), false)) }

// slugify applies GitHub's rule to plain text: lowercase it, keep letters, marks, numbers,
// connector punctuation such as "_", hyphens and spaces, and turn each space into a hyphen.
func slugify(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) ||
			unicode.Is(unicode.Pc, r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// slugger numbers repeated anchors the way GitHub does: the second "Usage" is usage-1, and a
// number already taken by another heading is skipped.
type slugger map[string]int

func (s slugger) slug(text string) string {
	base := slugify(text)
	if base == "" {
		return ""
	}
	result := base
	for {
		if _, taken := s[result]; !taken {
			break
		}
		s[base]++
		result = base + "-" + strconv.Itoa(s[base])
	}
	s[result] = 0
	return result
}

// headingText returns the text a Markdown heading shows: code spans keep their content, links
// their text, escapes and entities become the characters they stand for, and HTML tags and
// emphasis markers are dropped. Images show nothing, unless alt is set.
func headingText(s string, alt bool) string {
	var t richText
	pairs := pairBrackets(s)
	dests := newDestScanner(s)
	gt := -1 // the next '>' at or after i, found once and reused
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && isASCIIPunct(s[i+1]):
			t.add(s[i+1:i+2], true)
			i += 2
		case c == '`':
			width := run(s, i, '`')
			end := codeSpanEnd(s, i+width, width)
			if end < 0 {
				t.add(s[i:i+width], true)
				i += width
				continue
			}
			code := strings.ReplaceAll(s[i+width:end], "\n", " ")
			if len(code) > 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.TrimSpace(code) != "" {
				code = code[1 : len(code)-1]
			}
			t.add(code, true)
			i = end + width
		case c == '<':
			if gt < i {
				if gt = strings.IndexByte(s[i:], '>'); gt >= 0 {
					gt += i
				} else {
					gt = len(s) // none left: never search again
				}
			}
			switch end, dest, ok := autolink(s, i); {
			case ok:
				t.add(dest, true)
				i = end
			case strings.HasPrefix(s[i:], "<!--"):
				i = commentEnd(s, i)
			case gt < len(s) && oneTag.MatchString(s[i:gt+1]):
				i = gt + 1
			default:
				t.add("<", false)
				i++
			}
		case c == '&':
			if m := entity.FindString(s[i:]); m != "" {
				t.add(html.UnescapeString(m), true)
				i += len(m)
			} else {
				t.add("&", false)
				i++
			}
		case c == '[' || (c == '!' && i+1 < len(s) && s[i+1] == '['):
			if inner, end, image, ok := linkAt(s, i, pairs, dests); ok {
				if !image || alt {
					t.add(headingText(inner, alt), true)
				}
				i = end
				continue
			}
			t.add(s[i:i+1], false)
			i++
		default:
			_, size := utf8.DecodeRuneInString(s[i:])
			t.add(s[i:i+size], false)
			i += size
		}
	}
	return t.withoutEmphasis()
}

// linkAt reads a link or image at i: "[text](dest)", "[text][label]" or "[text][]". It returns
// the link text and the index just past the link.
func linkAt(s string, i int, pairs brackets, dests *destScanner) (inner string, end int, image, ok bool) {
	open := i
	if s[i] == '!' {
		open, image = i+1, true
	}
	closeAt := pairs.match(open)
	if closeAt < 0 || closeAt+1 >= len(s) {
		return "", 0, false, false
	}
	inner = s[open+1 : closeAt]
	switch s[closeAt+1] {
	case '(':
		if e, _, _, ok := dests.inlineDest(closeAt + 1); ok {
			return inner, e, image, true
		}
	case '[':
		if e := pairs.match(closeAt + 1); e >= 0 {
			return inner, e + 1, image, true
		}
	}
	return "", 0, false, false
}

// richText is text with a flag on each character that says whether it is literal (escaped, in
// code, or from an entity) and so can't mark emphasis.
type richText struct {
	runes   []rune
	literal []bool
}

func (t *richText) add(s string, literal bool) {
	for _, r := range s {
		t.runes = append(t.runes, r)
		t.literal = append(t.literal, literal)
	}
}

// withoutEmphasis returns the text without the underscores that mark emphasis, following
// CommonMark's flanking rules closely enough that __init__ loses them and snake_case keeps
// them. Asterisks and tildes are dropped from slugs anyway, so they are left in place.
func (t *richText) withoutEmphasis() string {
	type delim struct{ start, n int }
	drop := make([]bool, len(t.runes))
	var openers []delim
	for i := 0; i < len(t.runes); {
		if t.runes[i] != '_' || t.literal[i] {
			i++
			continue
		}
		n := 1
		for i+n < len(t.runes) && t.runes[i+n] == '_' && !t.literal[i+n] {
			n++
		}
		prev, next := ' ', ' '
		if i > 0 {
			prev = t.runes[i-1]
		}
		if i+n < len(t.runes) {
			next = t.runes[i+n]
		}
		left := !unicode.IsSpace(next) && (!isPunct(next) || unicode.IsSpace(prev) || isPunct(prev))
		right := !unicode.IsSpace(prev) && (!isPunct(prev) || unicode.IsSpace(next) || isPunct(next))
		canOpen := left && (!right || isPunct(prev))
		canClose := right && (!left || isPunct(next))
		if canClose && len(openers) > 0 {
			o := openers[len(openers)-1]
			openers = openers[:len(openers)-1]
			k := min(o.n, n)
			for j := 0; j < k; j++ {
				drop[o.start+o.n-1-j] = true
				drop[i+j] = true
			}
		} else if canOpen {
			openers = append(openers, delim{i, n})
		}
		i += n
	}
	var b strings.Builder
	for i, r := range t.runes {
		if !drop[i] {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isPunct(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }
