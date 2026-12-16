package markdown

import (
	"regexp"
	"strings"
)

// mask returns text with everything that cannot hold a real link blanked out: front matter,
// fenced and indented code blocks, inline code spans and HTML comments. Newlines are kept and
// every other byte becomes a space, so byte offsets and line numbers stay the same as in the
// original.
func mask(text string) string {
	b := []byte(text)
	maskBlocks(text, b)
	maskInline(b)
	return string(b)
}

func blank(b []byte, from, to int) {
	for i := from; i < to && i < len(b); i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
}

// lines gives access to the lines of a text by number.
type lines struct {
	text   string
	starts []int
}

func splitLines(text string) lines { return lines{text: text, starts: lineStarts(text)} }

func (l lines) len() int { return len(l.starts) }

// at returns line n without its newline.
func (l lines) at(n int) string {
	start, end := l.span(n)
	return strings.TrimSuffix(l.text[start:end], "\n")
}

// span returns the byte range of line n, including its newline.
func (l lines) span(n int) (int, int) {
	end := len(l.text)
	if n+1 < len(l.starts) {
		end = l.starts[n+1]
	}
	return l.starts[n], end
}

// maskBlocks blanks front matter, fenced code blocks and indented code blocks. It follows list
// items far enough to tell an indented code block from a list item's indented paragraph, and
// to find fences indented under a list item.
func maskBlocks(text string, b []byte) {
	ls := splitLines(text)
	n := frontMatterEnd(ls)
	if n > 0 {
		_, end := ls.span(n - 1)
		blank(b, 0, end)
	}

	var (
		lists     []int // content columns of the open list items, innermost last
		prevBlank = true
		paragraph bool // the previous line is paragraph text, which indented code can't interrupt
	)
	for ; n < ls.len(); n++ {
		quote, content := splitQuote(ls.at(n))
		indent, rest := measureIndent(content)
		if rest == "" {
			prevBlank, paragraph = true, false
			continue
		}
		item, itemWidth := listMarker(rest)
		for len(lists) > 0 && indent < lists[len(lists)-1] && (prevBlank || item) {
			lists = lists[:len(lists)-1]
		}
		base := 0
		if len(lists) > 0 {
			base = lists[len(lists)-1]
		}
		rel := indent - base

		if rel >= 4 && !paragraph {
			start, end := ls.span(n)
			blank(b, start, end)
			prevBlank = false
			continue
		}
		if rel <= 3 {
			if fence, width, ok := openFence(rest); ok {
				n = maskFence(ls, b, n, quote, indent, fence, width)
				prevBlank, paragraph = false, false
				continue
			}
		}
		prevBlank = false
		switch {
		case item && rel <= 3:
			lists = append(lists, indent+itemWidth)
			paragraph = strings.TrimSpace(rest[min(itemWidth, len(rest)):]) != ""
		case rest[0] == '#' && atxHeading.MatchString(rest), isThematicBreak(rest):
			paragraph = false
		default:
			paragraph = true
		}
	}
}

// maskFence blanks the fenced code block that opens on line n and returns the line it closes
// on. A fence that is never closed runs to the end of the file.
func maskFence(ls lines, b []byte, n, quote, indent int, fence byte, width int) int {
	start, _ := ls.span(n)
	for k := n + 1; k < ls.len(); k++ {
		q, content := splitQuote(ls.at(k))
		if q < quote && strings.TrimSpace(content) != "" {
			_, end := ls.span(k - 1)
			blank(b, start, end) // the block quote holding the fence ended
			return k - 1
		}
		closeIndent, rest := measureIndent(content)
		if closeIndent < indent+4 && closesFence(rest, fence, width) {
			_, end := ls.span(k)
			blank(b, start, end)
			return k
		}
	}
	blank(b, start, len(b))
	return ls.len()
}

// frontMatterEnd returns the number of lines taken by YAML ("---") or TOML ("+++") front
// matter at the top of the file, or 0 when there is none.
func frontMatterEnd(ls lines) int {
	if ls.len() < 2 {
		return 0
	}
	first := strings.TrimRight(ls.at(0), " \t")
	if first != "---" && first != "+++" {
		return 0
	}
	for k := 1; k < ls.len(); k++ {
		l := strings.TrimRight(ls.at(k), " \t")
		if l == first || (first == "---" && l == "...") {
			return k + 1
		}
	}
	return 0
}

// splitQuote counts the block quote markers ("> ") at the start of a line and returns the
// rest of the line.
func splitQuote(line string) (int, string) {
	depth := 0
	for {
		t := strings.TrimLeft(line, " ")
		if len(line)-len(t) > 3 || !strings.HasPrefix(t, ">") {
			return depth, line
		}
		depth++
		line = t[1:]
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			line = line[1:]
		}
	}
}

// measureIndent returns the column of the first character that isn't a space or tab, with tabs
// expanded to multiples of four, and the line from that character on.
func measureIndent(line string) (int, string) {
	col := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			col++
		case '\t':
			col += 4 - col%4
		default:
			return col, line[i:]
		}
	}
	return col, ""
}

var thematicBreak = regexp.MustCompile(`^(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)

// isThematicBreak reports whether a line (without its indent) is a thematic break: three or
// more of *, - or _, with spaces allowed between them.
func isThematicBreak(rest string) bool {
	return rest != "" && strings.IndexByte("*-_", rest[0]) >= 0 && thematicBreak.MatchString(rest)
}

// listMarker reports whether a line (without its indent) starts a list item, and how many
// columns the marker and the spaces after it take: "- " is 2, "10.  " is 5.
func listMarker(rest string) (bool, int) {
	if rest == "" || isThematicBreak(rest) {
		return false, 0
	}
	i := 0
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '+' {
		i = 1
	} else {
		for i < len(rest) && i < 9 && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 0 || i >= len(rest) || (rest[i] != '.' && rest[i] != ')') {
			return false, 0
		}
		i++
	}
	if i == len(rest) {
		return true, i + 1 // an empty item: its content starts one column after the marker
	}
	if rest[i] != ' ' && rest[i] != '\t' {
		return false, 0
	}
	spaces, after := measureIndent(rest[i:])
	if spaces > 4 || after == "" {
		spaces = 1 // the item starts with indented code, or is empty
	}
	return true, i + spaces
}

// openFence reports whether a line (without its indent) opens a fenced code block: three or
// more backticks or tildes. A backtick fence's info string may not contain a backtick.
func openFence(rest string) (byte, int, bool) {
	if len(rest) < 3 || (rest[0] != '`' && rest[0] != '~') {
		return 0, 0, false
	}
	c := rest[0]
	width := run(rest, 0, c)
	if width < 3 || (c == '`' && strings.IndexByte(rest[width:], '`') >= 0) {
		return 0, 0, false
	}
	return c, width, true
}

// closesFence reports whether a line (without its indent) closes a fence of width or more of c.
func closesFence(rest string, c byte, width int) bool {
	rest = strings.TrimRight(rest, " \t")
	return len(rest) >= width && run(rest, 0, c) == len(rest)
}

// maskInline blanks code spans and HTML comments in one left-to-right pass, so a "<!--" inside
// a code span does not start a comment and a backtick inside a comment does not start code.
// A code span opens with a run of backticks and closes with a run of the same length; a run
// with no partner is literal text. Code spans end at a blank line; comments do not.
func maskInline(b []byte) {
	s := string(b)
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\\':
			i += 2
		case s[i] == '`':
			width := run(s, i, '`')
			if closeAt := codeSpanEnd(s, i+width, width); closeAt >= 0 {
				blank(b, i, closeAt+width)
				i = closeAt + width
			} else {
				i += width
			}
		case strings.HasPrefix(s[i:], "<!--"):
			end := commentEnd(s, i)
			blank(b, i, end)
			i = end
		default:
			i++
		}
	}
}

// codeSpanEnd returns where the closing run of exactly width backticks starts, or -1.
func codeSpanEnd(s string, from, width int) int {
	for j := from; j < len(s); {
		if s[j] == '\n' && j+1 < len(s) && strings.TrimSpace(lineAt(s, j+1)) == "" {
			return -1
		}
		if s[j] != '`' {
			j++
			continue
		}
		w := run(s, j, '`')
		if w == width {
			return j
		}
		j += w
	}
	return -1
}

// commentEnd returns the index just past the comment that opens at i; an unclosed comment runs
// to the end of the text. "<!-->" and "<!--->" are complete, empty comments.
func commentEnd(s string, i int) int {
	body := i + len("<!--")
	switch {
	case strings.HasPrefix(s[body:], ">"):
		return body + 1
	case strings.HasPrefix(s[body:], "->"):
		return body + 2
	}
	if k := strings.Index(s[body:], "-->"); k >= 0 {
		return body + k + len("-->")
	}
	return len(s)
}

func run(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}
