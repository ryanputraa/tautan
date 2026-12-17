// Package report prints what a run found: for people in a terminal, for GitHub Actions, as a
// Markdown job summary, or as JSON for other tools.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ryanputraa/ferret/internal/check"
)

// Finding is one link in one place and what checking it found.
type Finding struct {
	File   string       `json:"file"`
	Line   int          `json:"line"`
	Col    int          `json:"col"`
	Dest   string       `json:"link"`
	Kind   string       `json:"kind"`
	Result check.Result `json:"result"`
}

// Summary counts a run.
type Summary struct {
	Files    int `json:"files"`
	Links    int `json:"links"`
	Web      int `json:"web"`
	Local    int `json:"local"`
	Broken   int `json:"broken"`
	Warnings int `json:"warnings"`
	Skipped  int `json:"skipped"`
	Cached   int `json:"cached"`
}

// Summarize counts findings. files is the number of files scanned.
func Summarize(findings []Finding, files int) Summary {
	s := Summary{Files: files, Links: len(findings)}
	for _, f := range findings {
		if f.Result.Status != check.Skipped {
			if strings.HasPrefix(f.Dest, "http://") || strings.HasPrefix(f.Dest, "https://") {
				s.Web++
			} else {
				s.Local++
			}
		}
		switch f.Result.Status {
		case check.Broken:
			s.Broken++
		case check.Warning:
			s.Warnings++
		case check.Skipped:
			s.Skipped++
		}
		if f.Result.Cached {
			s.Cached++
		}
	}
	return s
}

// Problems keeps the broken links and warnings, sorted by file and position.
func Problems(findings []Finding) []Finding {
	var out []Finding
	for _, f := range findings {
		if f.Result.Status == check.Broken || f.Result.Status == check.Warning {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	return out
}

// Text writes problems grouped by file, then one summary line.
func Text(w io.Writer, findings []Finding, s Summary, color bool) {
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	file := ""
	for _, f := range Problems(findings) {
		if f.File != file {
			if file != "" {
				fmt.Fprintln(w)
			}
			file = f.File
			fmt.Fprintln(w, paint("1", file))
		}
		mark := paint("31", "✗")
		if f.Result.Status == check.Warning {
			mark = paint("33", "!")
		}
		pos := fmt.Sprintf("%d:%d", f.Line, f.Col)
		fmt.Fprintf(w, "  %-8s %s %s  %s\n", pos, mark, f.Dest, paint("2", describe(f.Result)))
	}
	if file != "" {
		fmt.Fprintln(w)
	}
	line := SummaryLine(s)
	switch {
	case s.Broken > 0:
		line = paint("31", line)
	case s.Warnings > 0:
		line = paint("33", line)
	default:
		line = paint("32", line)
	}
	fmt.Fprintln(w, line)
}

// SummaryLine is the one-line verdict, e.g. "Checked 40 links in 6 files: 2 broken, 1 warning."
func SummaryLine(s Summary) string {
	checked := s.Links - s.Skipped
	head := fmt.Sprintf("Checked %d %s in %d %s", checked, plural(checked, "link"), s.Files, plural(s.Files, "file"))
	var parts []string
	if s.Broken > 0 {
		parts = append(parts, fmt.Sprintf("%d broken", s.Broken))
	}
	if s.Warnings > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", s.Warnings, plural(s.Warnings, "warning")))
	}
	if len(parts) == 0 {
		parts = append(parts, "all good")
	}
	var notes []string
	if s.Skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d skipped", s.Skipped))
	}
	if s.Cached > 0 {
		notes = append(notes, fmt.Sprintf("%d from the cache", s.Cached))
	}
	line := head + ": " + strings.Join(parts, ", ") + "."
	if len(notes) > 0 {
		line += " (" + strings.Join(notes, ", ") + ")"
	}
	return line
}

// GitHub writes workflow commands, so each problem shows on the line it is on in a pull request.
func GitHub(w io.Writer, findings []Finding, s Summary) {
	for _, f := range Problems(findings) {
		level, title := "error", "Broken link"
		if f.Result.Status == check.Warning {
			level, title = "warning", "Link warning"
		}
		fmt.Fprintf(w, "::%s file=%s,line=%d,col=%d,title=%s::%s\n", level, escapeProperty(f.File), f.Line,
			f.Col, escapeProperty(title), escapeData(f.Dest+": "+describe(f.Result)))
	}
	fmt.Fprintln(w, SummaryLine(s))
}

// Markdown writes a table for $GITHUB_STEP_SUMMARY or a pull request comment.
func Markdown(w io.Writer, findings []Finding, s Summary) {
	fmt.Fprintf(w, "### Links\n\n%s\n", SummaryLine(s))
	problems := Problems(findings)
	if len(problems) == 0 {
		return
	}
	fmt.Fprint(w, "\n| | Where | Link | Problem |\n| --- | --- | --- | --- |\n")
	for _, f := range problems {
		mark := "❌"
		if f.Result.Status == check.Warning {
			mark = "⚠️"
		}
		where := fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Col)
		fmt.Fprintf(w, "| %s | %s | %s | %s |\n", mark, cell(code(where)), cell(code(f.Dest)), cell(describe(f.Result)))
	}
}

// JSON writes the summary and every problem; with all set, every finding.
func JSON(w io.Writer, findings []Finding, s Summary, all bool) error {
	list := Problems(findings)
	if all {
		list = findings
	}
	if list == nil {
		list = []Finding{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Summary  Summary   `json:"summary"`
		Findings []Finding `json:"findings"`
	}{s, list})
}

func describe(r check.Result) string {
	reason := r.Reason
	if reason == "" {
		reason = string(r.Status)
	}
	if r.RedirectedTo != "" && r.Status != check.OK {
		reason += " → " + r.RedirectedTo
	}
	if r.Fix != "" {
		reason += " (did you mean " + r.Fix + "?)"
	}
	return reason
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// code wraps s in a code span, with a backtick run longer than any inside it.
func code(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

// cell makes text safe inside a table cell: a pipe would start a new column.
func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}

// escapeData and escapeProperty follow the GitHub Actions workflow command format.
func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}
