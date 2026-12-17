// Command ferret checks the links in Markdown files: links to other files, to headings, and
// to web pages.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ryanputraa/ferret/internal/config"
	"github.com/ryanputraa/ferret/internal/run"
)

// version is set at build time with -ldflags "-X main.version=v0.1.0"; go install fills it in
// from the module version instead.
var version = "dev"

func init() {
	if version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
}

const usage = `ferret checks the links in your Markdown: files, headings and web pages.

Usage:
  ferret [flags] [path ...]

Paths are files or directories; the default is the current directory. Directories are
searched for .md, .markdown and .mdx files, skipping .git, node_modules, vendor and other
dependency folders. Settings are read from .ferret.json in the current directory if it
exists, and flags override them. Flags may come before or after the paths.

What to check:
  -offline             files and headings only, no web requests
  -no-anchors          don't check #fragments in links to local files
  -remote-anchors      fetch web pages to check #fragments in links to them
  -warn-redirects      warn about permanent redirects, so links can be updated
  -ignore REGEXP       don't check links that match REGEXP (repeatable)
  -exclude GLOB        don't scan files that match GLOB, like docs/archive/** (repeatable)
  -accept CODE         count HTTP status CODE as working, like 403 (repeatable)
  -root DIR            resolve links that start with "/" from DIR (default .)
  -config FILE         read settings from FILE instead of .ferret.json

Web requests:
  -timeout DURATION    time limit for each request (default 15s)
  -concurrency N       requests in flight in total (default 16)
  -per-host N          requests in flight to one host (default 2)
  -retries N           extra tries after a 429, a 503 or a network error (default 2)
  -cache FILE          remember working links in FILE between runs
  -cache-ttl DURATION  how long a cached link counts as working (default 24h)
  -user-agent TEXT     User-Agent header to send

Output:
  -format FORMAT       text, github, markdown or json (default: github inside GitHub
                       Actions, text elsewhere)
  -all                 with -format json, list working and skipped links too
  -strict              fail on warnings too: 401 and 403, rate limits, redirects, web anchors
  -no-color            no colors; NO_COLOR in the environment does the same
  -quiet               no progress line
  -version             print the version and exit

Exit status:
  0  no broken links (warnings alone pass unless -strict is given)
  1  at least one broken link
  2  the run itself failed: a bad flag, path or settings file, or an interruption

Examples:
  ferret                            check every Markdown file in this directory and below
  ferret -offline README.md docs    files and headings only, fast enough for a pre-commit hook
  ferret -format json -all > links.json
`

// stringList collects a flag that may be given more than once.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ", ") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// statusList collects HTTP status codes from a flag that may be given more than once.
type statusList []int

func (l *statusList) String() string { return fmt.Sprint(*l) }
func (l *statusList) Set(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil || n < 100 || n > 999 {
		return fmt.Errorf("%q is not an HTTP status code", v)
	}
	*l = append(*l, n)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl-C stops at once
	}()
	code := Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// Main runs the command and returns its exit code; it is separate from main for tests.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ferret", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {} // -h prints the usage to stdout below; errors get a short hint

	f := defineFlags(fs)
	paths, err := parseArgs(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return run.ExitOK
		}
		fmt.Fprintln(stderr, "Run 'ferret -h' for help.")
		return run.ExitUsage
	}
	if f.version {
		fmt.Fprintln(stdout, "ferret", version)
		return run.ExitOK
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if (set["concurrency"] && f.concurrency < 1) || (set["per-host"] && f.perHost < 1) {
		fmt.Fprintln(stderr, "ferret: -concurrency and -per-host must be at least 1")
		return run.ExitUsage
	}
	if set["retries"] && f.retries < 0 {
		fmt.Fprintln(stderr, "ferret: -retries must be 0 or more")
		return run.ExitUsage
	}

	c, err := loadConfig(f.config)
	if err != nil {
		fmt.Fprintln(stderr, "ferret:", err)
		return run.ExitUsage
	}
	c.Ignore = append(c.Ignore, f.ignore...)
	c.Exclude = append(c.Exclude, f.exclude...)
	c.Accept = append(c.Accept, f.accept...)
	if f.root != "" {
		c.Root = f.root
	}
	if f.timeout > 0 {
		c.Timeout = config.Duration(f.timeout)
	}
	if set["concurrency"] {
		c.Concurrency = f.concurrency
	}
	if set["per-host"] {
		c.PerHost = f.perHost
	}
	if set["retries"] {
		c.Retries = &f.retries
	}
	if f.noAnchors {
		off := false
		c.Anchors = &off
	}
	c.RemoteAnchors = c.RemoteAnchors || f.remoteAnchors
	c.WarnRedirects = c.WarnRedirects || f.warnRedirects
	if f.cache != "" {
		c.Cache = f.cache
	}
	if f.cacheTTL > 0 {
		c.CacheTTL = config.Duration(f.cacheTTL)
	}
	if f.userAgent != "" {
		c.UserAgent = f.userAgent
	}
	if c.UserAgent == "" {
		c.UserAgent = "ferret/" + version + " (link checker; +https://github.com/ryanputraa/ferret)"
	}

	out := f.format
	inActions := os.Getenv("GITHUB_ACTIONS") == "true"
	if out == "" {
		out = "text"
		if inActions {
			out = "github"
		}
	}
	opts := run.Options{
		Paths:   paths,
		Config:  c,
		Offline: f.offline,
		Strict:  f.strict,
		Format:  out,
		All:     f.all,
		Color:   out == "text" && !f.noColor && os.Getenv("NO_COLOR") == "" && isTerminal(stdout),
		Stdout:  stdout,
	}
	if inActions && out != "markdown" {
		opts.SummaryFile = os.Getenv("GITHUB_STEP_SUMMARY")
	}
	if !f.quiet && isTerminal(stderr) {
		opts.Progress = stderr
	}

	start := time.Now()
	code, err := run.Run(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, "ferret:", err)
		return code
	}
	if out == "text" && opts.Progress != nil {
		fmt.Fprintf(stderr, "Done in %s.\n", time.Since(start).Round(100*time.Millisecond))
	}
	return code
}

// flags holds the command-line flags. Their help is in usage, not here, so it can be grouped.
type flags struct {
	config, format, root, cache, userAgent                        string
	offline, strict, all, noAnchors, remoteAnchors, warnRedirects bool
	noColor, quiet, version                                       bool
	timeout, cacheTTL                                             time.Duration
	concurrency, perHost, retries                                 int
	ignore, exclude                                               stringList
	accept                                                        statusList
}

func defineFlags(fs *flag.FlagSet) *flags {
	f := &flags{}
	fs.StringVar(&f.config, "config", "", "")
	fs.StringVar(&f.format, "format", "", "")
	fs.StringVar(&f.root, "root", "", "")
	fs.StringVar(&f.cache, "cache", "", "")
	fs.StringVar(&f.userAgent, "user-agent", "", "")
	fs.BoolVar(&f.offline, "offline", false, "")
	fs.BoolVar(&f.strict, "strict", false, "")
	fs.BoolVar(&f.all, "all", false, "")
	fs.BoolVar(&f.noAnchors, "no-anchors", false, "")
	fs.BoolVar(&f.remoteAnchors, "remote-anchors", false, "")
	fs.BoolVar(&f.warnRedirects, "warn-redirects", false, "")
	fs.BoolVar(&f.noColor, "no-color", false, "")
	fs.BoolVar(&f.quiet, "quiet", false, "")
	fs.BoolVar(&f.version, "version", false, "")
	fs.DurationVar(&f.timeout, "timeout", 0, "")
	fs.DurationVar(&f.cacheTTL, "cache-ttl", 0, "")
	fs.IntVar(&f.concurrency, "concurrency", 0, "")
	fs.IntVar(&f.perHost, "per-host", 0, "")
	fs.IntVar(&f.retries, "retries", 0, "")
	fs.Var(&f.ignore, "ignore", "")
	fs.Var(&f.exclude, "exclude", "")
	fs.Var(&f.accept, "accept", "")
	return f
}

// parseArgs parses flags wherever they appear among the paths, so "ferret docs -offline"
// works. Everything after "--" is a path.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var paths []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return paths, nil
		}
		if used := len(args) - len(rest); used > 0 && args[used-1] == "--" {
			return append(paths, rest...), nil
		}
		paths = append(paths, rest[0])
		args = rest[1:]
	}
}

// loadConfig reads the settings file named with -config, or .ferret.json if it exists.
func loadConfig(path string) (config.Config, error) {
	if path == "" {
		if _, err := os.Stat(config.FileName); err != nil {
			return config.Config{}, nil
		}
		path = config.FileName
	}
	return config.Load(path)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
