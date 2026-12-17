// Package run ties scanning, checking and reporting together; cmd/ferret only parses flags.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ryanputraa/ferret/internal/check"
	"github.com/ryanputraa/ferret/internal/config"
	"github.com/ryanputraa/ferret/internal/markdown"
	"github.com/ryanputraa/ferret/internal/report"
)

// Exit codes.
const (
	ExitOK     = 0
	ExitBroken = 1
	ExitUsage  = 2
)

// Options is one run.
type Options struct {
	Paths   []string
	Config  config.Config
	Offline bool   // check files and headings only
	Strict  bool   // warnings fail the run too
	Format  string // text, github, markdown or json
	All     bool   // json: include links that work
	Color   bool
	// Progress, when set, gets "\rchecking web links 12/40" style updates.
	Progress io.Writer
	Stdout   io.Writer
	// SummaryFile, when set, also gets the Markdown report appended, e.g. $GITHUB_STEP_SUMMARY.
	SummaryFile string
	Transport   http.RoundTripper // tests only
}

// skipDirs are never scanned: version control, dependencies and tool caches.
var skipDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true, "bower_components": true,
	"vendor": true, ".venv": true, "venv": true, "__pycache__": true, ".tox": true, ".nox": true,
	".terraform": true,
}

var markdownExt = map[string]bool{".md": true, ".markdown": true, ".mdx": true}

// Run checks every Markdown file under the paths and writes a report. It returns an exit code
// and an error only for problems with the run itself, such as a missing path.
func Run(ctx context.Context, o Options) (int, error) {
	switch o.Format {
	case "", "text", "github", "markdown", "json":
	default:
		return ExitUsage, fmt.Errorf("unknown format %q (use text, github, markdown or json)", o.Format)
	}
	c := o.Config
	root := c.Root
	if root == "" {
		root = "."
	}
	excludes, err := compileGlobs(c.Exclude)
	if err != nil {
		return ExitUsage, err
	}
	ignores, err := compileRegexps(c.Ignore)
	if err != nil {
		return ExitUsage, err
	}
	if len(o.Paths) == 0 {
		o.Paths = []string{"."}
	}
	files, err := collect(o.Paths, root, excludes)
	if err != nil {
		return ExitUsage, err
	}

	anchors := c.Anchors == nil || *c.Anchors
	local := &check.Local{Root: root, Anchors: anchors}

	type pending struct {
		finding report.Finding
		url     string
	}
	var findings []report.Finding
	var web []pending
	docs, err := parseAll(files)
	if err != nil {
		return ExitUsage, err
	}
	for i, file := range files {
		local.SetAnchors(file, docs[i].Anchors)
	}
	for i, file := range files {
		doc := docs[i]
		shown := display(root, file)
		for _, l := range doc.Links {
			if l.Kind == markdown.Reference {
				continue // its definition holds the same destination and is checked once
			}
			f := report.Finding{File: shown, Line: l.Line, Col: l.Col, Dest: l.Dest, Kind: string(l.Kind)}
			switch target, kind := classify(l, ignores); kind {
			case targetSkip:
				f.Result = check.Result{Status: check.Skipped, Reason: target}
			case targetUndefined:
				f.Result = check.Result{Status: check.Broken, Reason: "no definition for reference [" + l.Dest + "]"}
			case targetLocal:
				f.Result = local.Check(file, l.Dest)
			case targetWeb:
				if o.Offline {
					f.Result = check.Result{Status: check.Skipped, Reason: "offline"}
				} else {
					web = append(web, pending{f, target})
					continue
				}
			}
			findings = append(findings, f)
		}
	}

	if len(web) > 0 {
		remote := remoteFrom(c, o.Transport)
		if c.Cache != "" {
			ttl := time.Duration(c.CacheTTL)
			if ttl == 0 {
				ttl = 24 * time.Hour
			}
			remote.Cache = check.OpenCache(c.Cache, ttl)
		}
		urls := make([]string, len(web))
		for i, p := range web {
			urls[i] = p.url
		}
		total := len(uniqueCount(urls))
		var done atomic.Int32
		var progressMu sync.Mutex
		results := remote.CheckAll(ctx, urls, func(string, check.Result) {
			if o.Progress != nil {
				n := done.Add(1)
				progressMu.Lock()
				fmt.Fprintf(o.Progress, "\rchecking web links %d/%d", n, total)
				progressMu.Unlock()
			}
		})
		if o.Progress != nil {
			fmt.Fprint(o.Progress, "\r\x1b[K")
		}
		for _, p := range web {
			res, ok := results[p.url]
			if !ok {
				res = check.Result{Status: check.Skipped, Reason: "cancelled"}
			}
			p.finding.Result = res
			findings = append(findings, p.finding)
		}
		if remote.Cache != nil {
			if err := remote.Cache.Save(); err != nil {
				fmt.Fprintln(os.Stderr, "ferret: could not save the cache:", err)
			}
		}
	}

	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	summary := report.Summarize(findings, len(files))
	switch o.Format {
	case "", "text":
		report.Text(o.Stdout, findings, summary, o.Color)
	case "github":
		report.GitHub(o.Stdout, findings, summary)
	case "markdown":
		report.Markdown(o.Stdout, findings, summary)
	case "json":
		if err := report.JSON(o.Stdout, findings, summary, o.All); err != nil {
			return ExitUsage, err
		}
	}

	if o.SummaryFile != "" {
		if err := appendSummary(o.SummaryFile, findings, summary); err != nil {
			fmt.Fprintln(os.Stderr, "ferret: could not write the job summary:", err)
		}
	}

	if err := ctx.Err(); err != nil {
		return ExitUsage, errors.New("interrupted before every link was checked")
	}
	if summary.Broken > 0 || (o.Strict && summary.Warnings > 0) {
		return ExitBroken, nil
	}
	return ExitOK, nil
}

// parseAll reads and parses files on every CPU, returning documents in the same order.
func parseAll(files []string) ([]*markdown.Document, error) {
	docs := make([]*markdown.Document, len(files))
	errs := make([]error, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(files)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				src, err := os.ReadFile(files[i])
				if err != nil {
					errs[i] = err
					continue
				}
				docs[i] = markdown.Parse(src)
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	return docs, errors.Join(errs...)
}

func appendSummary(path string, findings []report.Finding, s report.Summary) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	report.Markdown(f, findings, s)
	return f.Close()
}

func remoteFrom(c config.Config, transport http.RoundTripper) *check.Remote {
	r := &check.Remote{
		Transport:     transport,
		UserAgent:     c.UserAgent,
		Timeout:       time.Duration(c.Timeout),
		Concurrency:   c.Concurrency,
		PerHost:       c.PerHost,
		Retries:       2,
		MaxRetryWait:  time.Duration(c.MaxRetryWait),
		Headers:       c.Headers,
		Accept:        c.Accept,
		Anchors:       c.RemoteAnchors,
		WarnRedirects: c.WarnRedirects,
	}
	if c.Retries != nil {
		r.Retries = *c.Retries
	}
	if r.Concurrency == 0 {
		r.Concurrency = 16
	}
	if r.PerHost == 0 {
		r.PerHost = 2
	}
	if r.MaxRetryWait == 0 {
		r.MaxRetryWait = 30 * time.Second
	}
	return r
}

type targetKind int

const (
	targetSkip targetKind = iota
	targetUndefined
	targetLocal
	targetWeb
)

var scheme = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.\-]*):`)

// classify decides how a destination is checked. For targetWeb it returns the URL to request;
// for targetSkip, the reason.
func classify(l markdown.Link, ignores []*regexp.Regexp) (string, targetKind) {
	if l.Kind == markdown.Undefined {
		return "", targetUndefined
	}
	d := l.Dest
	for _, re := range ignores {
		if re.MatchString(d) {
			return "ignored by pattern " + re.String(), targetSkip
		}
	}
	if strings.Contains(d, "{{") || strings.Contains(d, "{%") {
		return "template placeholder", targetSkip
	}
	if strings.HasPrefix(d, "//") {
		d = "https:" + d
	}
	m := scheme.FindStringSubmatch(d)
	if m == nil {
		return d, targetLocal
	}
	switch strings.ToLower(m[1]) {
	case "http", "https":
		u, err := url.Parse(d)
		if err == nil && reservedHost(u.Hostname()) {
			return "local or reserved address", targetSkip
		}
		return d, targetWeb
	default:
		return m[1] + ": links are not checked", targetSkip
	}
}

// reservedHost is true for addresses that only work on the writer's machine or are reserved
// for documentation (RFC 2606 and RFC 6761), such as localhost, example.com and anything under
// .test or .example.
func reservedHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	switch h {
	case "localhost", "0.0.0.0", "example.com", "example.net", "example.org":
		return true
	}
	for _, suffix := range []string{
		".localhost", ".local", ".test", ".example", ".invalid", ".internal",
		".example.com", ".example.net", ".example.org",
	} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()
	}
	return false
}

func collect(paths []string, root string, excludes []config.Glob) ([]string, error) {
	seen := map[string]bool{}
	var files []string
	excluded := func(p string) bool {
		rel := display(root, p)
		for _, g := range excludes {
			if g.Match(rel) {
				return true
			}
		}
		return false
	}
	add := func(p string, named bool) {
		if !seen[p] && (named || !excluded(p)) {
			seen[p] = true
			files = append(files, p)
		}
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("%s: no such file or directory", p)
		}
		if !info.IsDir() {
			// A file named on the command line is read whatever its extension,
			// and even if an exclude pattern matches it.
			add(filepath.Clean(p), true)
			continue
		}
		dir := p
		if l, err := os.Lstat(p); err == nil && l.Mode()&fs.ModeSymlink != 0 {
			// WalkDir does not follow a link, even the one it starts at; a trailing
			// separator makes it read the directory the link points to.
			dir = p + string(filepath.Separator)
		}
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != dir && (skipDirs[d.Name()] || excluded(path)) {
					return filepath.SkipDir
				}
				return nil
			}
			if markdownExt[strings.ToLower(filepath.Ext(path))] {
				add(path, false)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func display(root, path string) string { return check.DisplayPath(root, path) }

func compileGlobs(patterns []string) ([]config.Glob, error) {
	out := make([]config.Glob, 0, len(patterns))
	for _, p := range patterns {
		g, err := config.CompileGlob(p)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func compileRegexps(patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("ignore pattern %q: %w", p, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func uniqueCount(urls []string) map[string]bool {
	m := map[string]bool{}
	for _, u := range urls {
		m[u] = true
	}
	return m
}
