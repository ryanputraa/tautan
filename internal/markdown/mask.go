package markdown

import (
	"strings"
)

// mask returns text with everything that cannot hold a real link blanked out: front matter,
// fenced code blocks, inline code spans and HTML comments. Newlines are kept and every other
// byte becomes a space, so offsets, lines and columns stay the same as in the original.
func mask(text string) string {
	b := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}

	lines := lineStarts(text)
	line := func(n int) (int, int) {
		start := lines[n]
		end := len(text)
		if n+1 < len(lines) {
			end = lines[n+1]
		}
		return start, end
	}

	n := 0
	// Front matter: a "---" first line up to the next "---" or "...".
	if len(lines) > 1 && strings.TrimRight(lineText(text, lines, 0), " \t") == "---" {
		for k := 1; k < len(lines); k++ {
			l := strings.TrimRight(lineText(text, lines, k), " \t")
			if l == "---" || l == "..." {
				_, end := line(k)
				blank(0, end)
				n = k + 1
				break
			}
		}
	}

	for ; n < len(lines); n++ {
		fence, width, ok := openFence(lineText(text, lines, n))
		if !ok {
			continue
		}
		start, _ := line(n)
		closed := false
		for k := n + 1; k < len(lines); k++ {
			if closesFence(lineText(text, lines, k), fence, width) {
				_, end := line(k)
				blank(start, end)
				n = k
				closed = true
				break
			}
		}
		if !closed { // an unclosed fence runs to the end of the file
			blank(start, len(b))
			break
		}
	}

	maskComments(b, blank)
	maskCodeSpans(b, blank)
	return string(b)
}

func lineText(text string, lines []int, n int) string {
	start := lines[n]
	end := len(text)
	if n+1 < len(lines) {
		end = lines[n+1] - 1
	}
	return text[start:end]
}

// openFence reports whether a line opens a fenced code block: up to three spaces of indent, then
// three or more backticks or tildes. A backtick fence's info string may not contain a backtick.
func openFence(l string) (byte, int, bool) {
	trimmed := strings.TrimLeft(l, " ")
	if len(l)-len(trimmed) > 3 || len(trimmed) < 3 {
		return 0, 0, false
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return 0, 0, false
	}
	width := 0
	for width < len(trimmed) && trimmed[width] == c {
		width++
	}
	if width < 3 || (c == '`' && strings.IndexByte(trimmed[width:], '`') >= 0) {
		return 0, 0, false
	}
	return c, width, true
}

func closesFence(l string, c byte, width int) bool {
	trimmed := strings.TrimLeft(l, " ")
	if len(l)-len(trimmed) > 3 {
		return false
	}
	trimmed = strings.TrimRight(trimmed, " \t")
	if len(trimmed) < width {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != c {
			return false
		}
	}
	return true
}

func maskComments(b []byte, blank func(int, int)) {
	s := string(b)
	for i := 0; ; {
		open := strings.Index(s[i:], "<!--")
		if open < 0 {
			return
		}
		open += i
		closeAt := strings.Index(s[open+4:], "-->")
		if closeAt < 0 {
			blank(open, len(b))
			return
		}
		end := open + 4 + closeAt + 3
		blank(open, end)
		i = end
	}
}

// maskCodeSpans blanks `code` spans. A span opens with a run of backticks and closes with a run
// of the same length; a run with no partner is literal text. Spans do not cross blank lines.
func maskCodeSpans(b []byte, blank func(int, int)) {
	s := string(b)
	for i := 0; i < len(s); {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] != '`' {
			i++
			continue
		}
		width := run(s, i, '`')
		closeAt := -1
		for j := i + width; j < len(s); {
			if s[j] == '\n' && j+1 < len(s) && strings.TrimSpace(lineAt(s, j+1)) == "" {
				break
			}
			if s[j] != '`' {
				j++
				continue
			}
			w := run(s, j, '`')
			if w == width {
				closeAt = j
				break
			}
			j += w
		}
		if closeAt < 0 {
			i += width
			continue
		}
		blank(i, closeAt+width)
		i = closeAt + width
	}
}

func run(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}
