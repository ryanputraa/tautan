package markdown

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	atxHeading   = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	setextMarker = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t]*$`)

	inlineImage = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	inlineLink  = regexp.MustCompile(`\[([^\]]*)\](?:\([^)]*\)|\[[^\]]*\])`)
	htmlTagRe   = regexp.MustCompile(`<[^>]+>`)
)

// headingAnchors returns the slug of every heading, as GitHub generates them. It reads the
// original text for the heading words and the masked text to skip headings inside code.
func headingAnchors(text, masked string) map[string]bool {
	anchors := map[string]bool{}
	seen := map[string]int{}
	add := func(heading string) {
		base := Slug(heading)
		slug := base
		if n, dup := seen[base]; dup {
			slug = base + "-" + strconv.Itoa(n)
		}
		seen[base]++
		anchors[slug] = true
	}

	orig := strings.Split(text, "\n")
	mlines := strings.Split(masked, "\n")
	for i, l := range mlines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if m := atxHeading.FindStringSubmatch(orig[i]); m != nil {
			add(m[2])
			continue
		}
		// Setext: a paragraph line underlined with === or ---.
		if i+1 < len(mlines) && setextMarker.MatchString(mlines[i+1]) && !isBlockStart(orig[i]) &&
			(i == 0 || strings.TrimSpace(mlines[i-1]) == "" || atxHeading.MatchString(orig[i-1])) {
			add(strings.TrimSpace(orig[i]))
		}
	}
	return anchors
}

func isBlockStart(l string) bool {
	t := strings.TrimLeft(l, " ")
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "|") {
		return true
	}
	if len(t) > 1 && strings.IndexByte("-*+", t[0]) >= 0 && t[1] == ' ' {
		return true
	}
	return setextMarker.MatchString(l)
}

// Slug turns heading text into the anchor GitHub gives it: markup is reduced to its text, the
// result is lowercased, punctuation is dropped, and each space becomes a hyphen.
func Slug(heading string) string {
	t := inlineImage.ReplaceAllString(heading, "$1")
	t = inlineLink.ReplaceAllString(t, "$1")
	t = htmlTagRe.ReplaceAllString(t, "")
	t = strings.ToLower(strings.TrimSpace(t))

	var b strings.Builder
	for _, r := range t {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_':
			b.WriteRune(r)
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r):
			b.WriteRune(r)
		}
	}
	return b.String()
}
