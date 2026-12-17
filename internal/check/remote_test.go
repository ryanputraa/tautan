package check

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newRemote() *Remote {
	r := &Remote{Timeout: 2 * time.Second, Concurrency: 8, PerHost: 2, Retries: 2, MaxRetryWait: time.Minute}
	r.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	return r
}

func TestRemoteVerdicts(t *testing.T) {
	var mux http.ServeMux
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusGone) })
	mux.HandleFunc("/no-head", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ok", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/temp", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ok", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<h2 id="user-content-install">Install</h2><a name='faq'></a>`)
	})
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	r := newRemote()
	r.Anchors = true
	r.WarnRedirects = true
	cases := []struct {
		path   string
		status Status
		reason string
	}{
		{"/ok", OK, ""},
		{"/gone", Broken, "410 Gone"},
		{"/missing", Broken, "404 Not Found"},
		{"/no-head", OK, ""},
		{"/private", Warning, "403 Forbidden: the site wants a login or blocks automated requests"},
		{"/old", Warning, "moved permanently, update the link"},
		{"/temp", OK, ""},
		{"/loop", Broken, "too many redirects"},
		{"/page#install", OK, ""},
		{"/page#FAQ", OK, ""},
		{"/page#nowhere", Warning, "no anchor #nowhere on the page"},
	}
	for _, c := range cases {
		got := r.Check(context.Background(), srv.URL+c.path)
		if got.Status != c.status || got.Reason != c.reason {
			t.Errorf("%s: got %s %q, want %s %q", c.path, got.Status, got.Reason, c.status, c.reason)
		}
	}
	if got := r.Check(context.Background(), srv.URL+"/old"); got.RedirectedTo != srv.URL+"/ok" {
		t.Errorf("redirect target = %q", got.RedirectedTo)
	}

	r.Accept = []int{403}
	if got := r.Check(context.Background(), srv.URL+"/private"); got.Status != OK {
		t.Errorf("accepted 403: %+v", got)
	}
}

func TestRetryAfterIsHonoured(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	r := newRemote()
	var waits []time.Duration
	r.sleep = func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	if got := r.Check(context.Background(), srv.URL); got.Status != OK {
		t.Fatalf("got %+v", got)
	}
	if len(waits) != 2 || waits[0] != 7*time.Second {
		t.Fatalf("waits = %v", waits)
	}

	r.Retries = 0
	calls.Store(0)
	if got := r.Check(context.Background(), srv.URL); got.Status != Warning || got.Code != 429 {
		t.Fatalf("out of retries: %+v", got)
	}

	r.Retries = 3
	r.MaxRetryWait = 5 * time.Second
	calls.Store(0)
	if got := r.Check(context.Background(), srv.URL); got.Reason != "429 Too Many Requests (asked to wait 7s)" {
		t.Fatalf("long wait: %+v", got)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if d, ok := retryAfter("120", now); !ok || d != 2*time.Minute {
		t.Errorf("seconds: %v %v", d, ok)
	}
	if d, ok := retryAfter("Thu, 01 Jan 2026 12:00:30 GMT", now); !ok || d != 30*time.Second {
		t.Errorf("date: %v %v", d, ok)
	}
	if _, ok := retryAfter("soon", now); ok {
		t.Error("garbage accepted")
	}
}

func TestNetworkErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.URL
	srv.Close() // nothing listens here any more

	r := newRemote()
	tries := 0
	r.sleep = func(ctx context.Context, d time.Duration) error { tries++; return nil }
	got := r.Check(context.Background(), addr+"/x")
	if got.Status != Broken || got.Reason != "connection refused" || tries != 2 {
		t.Fatalf("got %+v after %d waits", got, tries)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	r.Timeout = 50 * time.Millisecond
	r.Retries = 0
	if got := r.Check(context.Background(), slow.URL); got.Reason != "timed out" {
		t.Fatalf("slow: %+v", got)
	}
	if got := r.Check(context.Background(), "https://"); got.Reason != "not a valid URL" {
		t.Fatalf("invalid: %+v", got)
	}
}

func TestPerHostLimitAndHeaders(t *testing.T) {
	var inFlight, peak atomic.Int32
	var mu sync.Mutex
	auth := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		mu.Lock()
		auth[r.URL.Path] = r.Header.Get("Authorization") + "|" + r.Header.Get("User-Agent")
		mu.Unlock()
	}))
	defer srv.Close()

	r := newRemote()
	r.UserAgent = "test-agent"
	r.Headers = map[string]map[string]string{"127.0.0.1": {"Authorization": "Bearer t0k"}}
	var urls []string
	for i := range 10 {
		urls = append(urls, fmt.Sprintf("%s/p%d", srv.URL, i))
	}
	urls = append(urls, urls[0]) // duplicates are checked once
	var count atomic.Int32
	results := r.CheckAll(context.Background(), urls, func(string, Result) { count.Add(1) })
	if len(results) != 10 || count.Load() != 10 {
		t.Fatalf("results=%d callbacks=%d", len(results), count.Load())
	}
	if peak.Load() > 2 {
		t.Fatalf("peak concurrency to one host = %d, want <= 2", peak.Load())
	}
	if auth["/p3"] != "Bearer t0k|test-agent" {
		t.Fatalf("headers = %q", auth["/p3"])
	}
}

func TestCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/bad") {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "cache", "links.json")
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

	cache := OpenCache(path, time.Hour)
	cache.now = func() time.Time { return now }
	r := newRemote()
	r.Cache = cache
	r.Check(context.Background(), srv.URL+"/good")
	r.Check(context.Background(), srv.URL+"/bad")
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}

	again := OpenCache(path, time.Hour)
	again.now = func() time.Time { return now.Add(30 * time.Minute) }
	r.Cache = again
	before := calls.Load()
	if got := r.Check(context.Background(), srv.URL+"/good"); !got.Cached || got.Status != OK {
		t.Fatalf("good: %+v", got)
	}
	if got := r.Check(context.Background(), srv.URL+"/bad"); got.Cached || got.Status != Broken {
		t.Fatalf("bad: %+v", got)
	}
	if calls.Load()-before != 2 { // /bad is asked again: HEAD, then GET
		t.Fatalf("requests after reopening = %d", calls.Load()-before)
	}

	again.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, ok := again.Get(srv.URL + "/good"); ok {
		t.Fatal("expired entry returned")
	}
}

// anyHost sends requests for every host name to one test server.
func anyHost(srv *httptest.Server) http.RoundTripper {
	addr := srv.Listener.Addr().String()
	return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

func TestRetryAfterPausesTheWholeHost(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" && calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	r := newRemote()
	var mu sync.Mutex
	var waits []time.Duration
	r.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		return nil
	}
	if got := r.Check(context.Background(), srv.URL+"/a"); got.Status != OK {
		t.Fatalf("a: %+v", got)
	}
	// The fake sleep returned at once, so the host's pause is still running: /b must wait too.
	if got := r.Check(context.Background(), srv.URL+"/b"); got.Status != OK {
		t.Fatalf("b: %+v", got)
	}
	if len(waits) != 2 || waits[0] != 3*time.Second || waits[1] <= 2*time.Second || waits[1] > 3*time.Second {
		t.Fatalf("waits = %v", waits)
	}
}

func TestOneSlowHostDoesNotHoldUpOthers(t *testing.T) {
	var inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p; p = peak.Load() {
			if peak.CompareAndSwap(p, n) {
				break
			}
		}
		if r.Host == "slow.example.org" {
			time.Sleep(40 * time.Millisecond)
		}
	}))
	defer srv.Close()

	r := newRemote()
	r.Transport = anyHost(srv)
	r.Concurrency, r.PerHost = 2, 1
	var urls []string
	for i := range 5 {
		urls = append(urls, fmt.Sprintf("http://slow.example.org/%d", i))
	}
	urls = append(urls, "http://fast.example.org/")
	var mu sync.Mutex
	var order []string
	r.CheckAll(context.Background(), urls, func(u string, _ Result) {
		mu.Lock()
		order = append(order, u)
		mu.Unlock()
	})
	if len(order) != 6 {
		t.Fatalf("order = %v", order)
	}
	if i := indexOf(order, "http://fast.example.org/"); i > 1 {
		t.Fatalf("the fast host waited behind the slow one: %v", order)
	}
	if peak.Load() > 2 {
		t.Fatalf("peak = %d requests in flight, want <= 2", peak.Load())
	}
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

func TestFragmentsThatScriptsHandle(t *testing.T) {
	var methods []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>rendered by scripts</p>")
	}))
	defer srv.Close()

	r := newRemote()
	r.Transport = anyHost(srv)
	r.Anchors = true
	for _, u := range []string{
		"http://github.com/o/r/blob/main/x.go#L10-L20",
		"http://app.example.org/#/settings",
		"http://app.example.org/#!/old-style",
		"http://docs.example.org/page#:~:text=hello",
	} {
		if got := r.Check(context.Background(), u); got.Status != OK {
			t.Errorf("%s: %+v", u, got)
		}
	}
	if got := r.Check(context.Background(), "http://docs.example.org/page#real"); got.Status != Warning {
		t.Errorf("real fragment: %+v", got)
	}
	if strings.Join(methods, " ") != "HEAD HEAD HEAD HEAD GET" {
		t.Errorf("methods = %v", methods)
	}
}

func TestCancelledRunHasNoVerdicts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := newRemote()
	if got := r.CheckAll(ctx, []string{srv.URL + "/a", srv.URL + "/b"}, nil); len(got) != 0 {
		t.Fatalf("results = %v", got)
	}
}

// A header set for one host must not follow a redirect to another host. net/http drops only
// Authorization and cookies on such a redirect, and copies every other header.
func TestHeadersStayWithTheirHost(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	record := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen[name] = r.Header.Get("Private-Token") + "|" + r.Header.Get("User-Agent")
			mu.Unlock()
		}
	}
	other := httptest.NewServer(record("other"))
	defer other.Close()
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/back" {
			record("back")(w, r)
			return
		}
		http.Redirect(w, r, otherURL+"/elsewhere", http.StatusFound)
	}))
	defer start.Close()

	r := newRemote()
	r.UserAgent = "test-agent"
	r.Headers = map[string]map[string]string{
		"127.0.0.1": {"Private-Token": "s3cret", "User-Agent": "special-agent"},
	}
	if got := r.Check(context.Background(), start.URL+"/away"); got.Status != OK {
		t.Fatalf("got %+v", got)
	}
	if seen["other"] != "|test-agent" {
		t.Fatalf("the redirected request to another host got %q, want no token and the usual User-Agent", seen["other"])
	}
	if got := r.Check(context.Background(), start.URL+"/back"); got.Status != OK {
		t.Fatalf("got %+v", got)
	}
	if seen["back"] != "s3cret|special-agent" {
		t.Fatalf("the host's own request got %q", seen["back"])
	}
}

// Host names are not case-sensitive, so links to Docs.Site.dev and docs.site.dev share the
// per-host limit and any pause the host asks for.
func TestHostLimitIgnoresLetterCase(t *testing.T) {
	var inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := newRemote()
	r.PerHost = 1
	r.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	var urls []string
	for i := range 6 {
		host := "docs.site.dev"
		if i%2 == 1 {
			host = "Docs.Site.DEV"
		}
		urls = append(urls, fmt.Sprintf("http://%s/p%d", host, i))
	}
	for u, res := range r.CheckAll(context.Background(), urls, nil) {
		if res.Status != OK {
			t.Fatalf("%s: %+v", u, res)
		}
	}
	if peak.Load() > 1 {
		t.Fatalf("peak concurrency to one host = %d, want 1", peak.Load())
	}
}

// accept covers 429 and 503 too, as in the README's example settings: an accepted status is
// working at once, not retried and then reported.
func TestAcceptedRateLimitIsWorking(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/busy" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	r := newRemote()
	r.Accept = []int{429, 503}
	for _, path := range []string{"/limited", "/busy"} {
		calls.Store(0)
		if got := r.Check(context.Background(), srv.URL+path); got.Status != OK {
			t.Errorf("%s: got %+v", path, got)
		}
		if calls.Load() != 1 {
			t.Errorf("%s: %d requests, want 1", path, calls.Load())
		}
	}
}

// Without remote anchors, links to different parts of one page are one request: the fragment
// never reaches the server, so asking again would only add load.
func TestFragmentsOfOnePageAreOneRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()

	r := newRemote()
	urls := []string{srv.URL + "/page#install", srv.URL + "/page#usage", srv.URL + "/page"}
	var done atomic.Int32
	results := r.CheckAll(context.Background(), urls, func(string, Result) { done.Add(1) })
	for _, u := range urls {
		if results[u].Status != OK {
			t.Errorf("%s: %+v", u, results[u])
		}
	}
	if calls.Load() != 1 || done.Load() != 3 {
		t.Fatalf("%d requests and %d verdicts, want 1 and 3", calls.Load(), done.Load())
	}
}
