package check

import (
	"strings"
	"unicode/utf8"
)

// closest returns the candidate most like s, for a "did you mean" hint, or "" when none is
// close enough to be a likely typo or a renamed heading. Letter case is ignored.
func closest(s string, candidates []string) string {
	s = strings.ToLower(s)
	best, bestDist := "", -1
	for _, c := range candidates {
		lc := strings.ToLower(c)
		if lc == s {
			continue
		}
		d := distance(s, lc)
		shorter := min(utf8.RuneCountInString(s), utf8.RuneCountInString(lc))
		near := d <= max(1, (shorter+2)/3) ||
			(shorter >= 4 && (strings.HasPrefix(lc, s) || strings.HasPrefix(s, lc)))
		if near && (bestDist < 0 || d < bestDist) {
			best, bestDist = c, d
		}
	}
	return best
}

// distance is the Levenshtein edit distance between two strings, counted in characters.
func distance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
