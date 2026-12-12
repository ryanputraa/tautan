package check

import (
	"context"
	"fmt"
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
			w.WriteHeader(404)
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
