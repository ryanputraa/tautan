package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ryanputraa/ferret/internal/config"
	"github.com/ryanputraa/ferret/internal/markdown"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeWeb serves every host name from one test server, so links can use real-looking hosts.
func fakeWeb(t *testing.T) http.RoundTripper {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok", "/":
		case "/blocked":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

func fixture(t *testing.T) string {
	root := t.TempDir()
	write(t, root, "README.md", `# Demo

See the [guide](docs/guide.md#setup), the [API](docs/api.md) and [old notes](notes.md).
Jump to [usage](#usage) or [nowhere](#nowhere). Read [the spec][spec] and [typo][spek].
Web: http://docs.site.dev/ok, [missing](http://docs.site.dev/gone), [blocked](http://docs.site.dev/blocked).
Skipped: <mailto:hi@site.dev>, [local](http://localhost:3000/x), [ignored](https://ignored.dev/x).

## Usage

`+"```"+`
[in code](not-checked.md)
`+"```"+`

[spec]: http://docs.site.dev/ok
`)
	write(t, root, "docs/guide.md", "# Guide\n## Setup\nBack to [readme](../README.md#demo).\n")
	write(t, root, "docs/api.md", "# API\n")
	write(t, root, "CHANGELOG.md", "[dead](dead.md)\n")
	write(t, root, "node_modules/pkg/README.md", "[dead](dead.md)\n")
	return root
}

func options(t *testing.T, root string) (Options, *bytes.Buffer) {
	var out bytes.Buffer
	return Options{
		Paths:     []string{root},
		Config:    config.Config{Root: root, Ignore: []string{`ignored\.dev`}, Exclude: []string{"CHANGELOG.md"}},
		Stdout:    &out,
		Transport: fakeWeb(t),
	}, &out
}

func TestRunText(t *testing.T) {
	root := fixture(t)
	o, out := options(t, root)
	code, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if code != ExitBroken {
		t.Errorf("exit code = %d", code)
	}
	text := out.String()
	for _, want := range []string{
		"README.md\n",
		"3:78     ✗ notes.md  file not found: notes.md",
		"4:38     ✗ #nowhere  no heading or anchor #nowhere in README.md",
		"✗ spek  no definition for reference [spek]",
		"✗ http://docs.site.dev/gone  404 Not Found",
		"! http://docs.site.dev/blocked  403 Forbidden",
		"Checked 11 links in 3 files: 4 broken, 1 warning. (3 skipped)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"CHANGELOG", "node_modules", "not-checked", "guide.md#setup", "mailto"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("unexpected %q in:\n%s", unwanted, text)
		}
	}
}

func TestRunOfflineAndStrict(t *testing.T) {
	root := fixture(t)
	write(t, root, "README.md", "# Demo\n[guide](docs/guide.md) and [web](http://docs.site.dev/blocked)\n")

	o, out := options(t, root)
	o.Offline = true
	if code, _ := Run(context.Background(), o); code != ExitOK {
		t.Fatalf("offline: exit %d\n%s", code, out)
	}
	if !strings.Contains(out.String(), "Checked 2 links in 3 files: all good. (1 skipped)") {
		t.Fatalf("offline output:\n%s", out)
	}

	o, out = options(t, root)
	if code, _ := Run(context.Background(), o); code != ExitOK {
		t.Fatalf("warning alone failed the run:\n%s", out)
	}
	o, out = options(t, root)
	o.Strict = true
	if code, _ := Run(context.Background(), o); code != ExitBroken {
		t.Fatalf("strict: warning did not fail the run:\n%s", out)
	}
}

func TestRunFormats(t *testing.T) {
	root := fixture(t)

	o, out := options(t, root)
	o.Format = "github"
	Run(context.Background(), o)
	if !strings.Contains(out.String(), "::error file=README.md,line=5,col=") ||
		!strings.Contains(out.String(), "title=Broken link::http://docs.site.dev/gone: 404 Not Found") ||
		!strings.Contains(out.String(), "::warning file=README.md") {
		t.Errorf("github:\n%s", out)
	}

	summaryFile := filepath.Join(t.TempDir(), "summary.md")
	os.WriteFile(summaryFile, []byte("earlier step\n"), 0o644)
	o.SummaryFile = summaryFile
	Run(context.Background(), o)
	if b, _ := os.ReadFile(summaryFile); !strings.HasPrefix(string(b), "earlier step\n### Links\n") {
		t.Errorf("job summary:\n%s", b)
	}

	o, out = options(t, root)
	o.Format = "markdown"
	Run(context.Background(), o)
	if !strings.Contains(out.String(), "| ❌ | `README.md:5:41` | `http://docs.site.dev/gone` | 404 Not Found |") {
		t.Errorf("markdown:\n%s", out)
	}

	o, out = options(t, root)
	o.Format = "json"
	o.All = true
	Run(context.Background(), o)
	var parsed struct {
		Summary  struct{ Broken, Warnings, Links int }
		Findings []struct {
			File, Link string
			Result     struct{ Status string }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if parsed.Summary.Broken != 4 || parsed.Summary.Links != 14 || len(parsed.Findings) != 14 {
		t.Errorf("json summary %+v with %d findings", parsed.Summary, len(parsed.Findings))
	}

	o, _ = options(t, root)
	o.Format = "xml"
	if code, err := Run(context.Background(), o); code != ExitUsage || err == nil {
		t.Errorf("unknown format: %d %v", code, err)
	}
}

func TestRunMissingPath(t *testing.T) {
	o, _ := options(t, t.TempDir())
	o.Paths = []string{"/no/such/dir"}
	if code, err := Run(context.Background(), o); code != ExitUsage || err == nil {
		t.Fatalf("got %d %v", code, err)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]targetKind{
		"docs/a.md":                        targetLocal,
		"#top":                             targetLocal,
		"https://go.dev/doc":               targetWeb,
		"//cdn.site.dev/x.js":              targetWeb,
		"mailto:me@site.dev":               targetSkip,
		"tel:+62123":                       targetSkip,
		"http://127.0.0.1:8080":            targetSkip,
		"http://192.168.1.10/admin":        targetSkip,
		"https://api.local/x":              targetSkip,
		"https://www.example/x":            targetSkip,
		"{{ site.baseurl }}/x":             targetSkip,
		"https://github.com/a/b#L10":       targetWeb,
		"https://example.com/your-webhook": targetSkip,
		"https://api.example.org/v1":       targetSkip,
		"https://example.community/":       targetWeb,
	}
	for dest, want := range cases {
		if _, got := classify(markdown.Link{Dest: dest, Kind: markdown.Inline}, nil); got != want {
			t.Errorf("%s: got %d, want %d", dest, got, want)
		}
	}
	if target, _ := classify(markdown.Link{Dest: "//cdn.site.dev/x.js"}, nil); target != "https://cdn.site.dev/x.js" {
		t.Errorf("protocol-relative: %s", target)
	}
}

func TestRunSuggestsFixes(t *testing.T) {
	root := fixture(t)
	write(t, root, "README.md", "# Demo\n## Usage\n[a](docs/Guide.md) [b](#usag) [c](docs/gide.md#setup)\n")
	o, out := options(t, root)
	o.Offline = true
	if code, _ := Run(context.Background(), o); code != ExitBroken {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"docs/Guide.md  wrong letter case (did you mean docs/guide.md?)",
		"#usag  no heading or anchor #usag in README.md (did you mean #usage?)",
		"docs/gide.md#setup  file not found: docs/gide.md (did you mean docs/guide.md#setup?)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestRunInterrupted(t *testing.T) {
	root := fixture(t)
	o, _ := options(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code, err := Run(ctx, o); code != ExitUsage || err == nil {
		t.Fatalf("got %d %v", code, err)
	}
}

func TestRunRelativeRoot(t *testing.T) {
	root := fixture(t)
	t.Chdir(root)
	var out bytes.Buffer
	o := Options{
		Paths:   []string{filepath.Join(root, "docs"), "README.md"},
		Config:  config.Config{Exclude: []string{"docs/api.md"}},
		Offline: true,
		Stdout:  &out,
	}
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "in 2 files") || strings.Contains(out.String(), root) {
		t.Fatalf("paths are not shown relative to the root, or the exclude was missed:\n%s", out.String())
	}
}

func TestNamedFilesAreCheckedEvenIfExcluded(t *testing.T) {
	root := fixture(t)
	t.Chdir(root)
	var out bytes.Buffer
	o := Options{
		Paths:   []string{"docs/api.md"},
		Config:  config.Config{Exclude: []string{"docs/api.md"}},
		Offline: true,
		Stdout:  &out,
	}
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "in 1 file") {
		t.Fatalf("a file named on the command line was excluded:\n%s", out.String())
	}
}

// An unknown format is a usage error found before any link is checked, so a typo in a CI
// workflow does not cost a full run of web requests first.
func TestUnknownFormatFailsBeforeChecking(t *testing.T) {
	root := fixture(t)
	o, out := options(t, root)
	o.Format = "jsno"
	var requests atomic.Int32
	o.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, errors.New("no network in this test")
	})
	code, err := Run(context.Background(), o)
	if code != ExitUsage || err == nil || !strings.Contains(err.Error(), `unknown format "jsno"`) {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if requests.Load() != 0 || out.Len() != 0 {
		t.Fatalf("%d web requests and output %q before the format was rejected", requests.Load(), out.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A directory named on the command line is read even when it is a symbolic link, rather than
// passing with no files checked.
func TestNamedDirectoryCanBeASymlink(t *testing.T) {
	root := t.TempDir()
	write(t, root, "shared/guide.md", "[dead](dead.md)\n")
	if err := os.Symlink(filepath.Join(root, "shared"), filepath.Join(root, "docs")); err != nil {
		t.Skip("cannot make a symbolic link here:", err)
	}
	t.Chdir(root)
	var out bytes.Buffer
	o := Options{Paths: []string{"docs"}, Offline: true, Stdout: &out}
	code, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if code != ExitBroken || !strings.Contains(out.String(), "docs/guide.md") {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
}
