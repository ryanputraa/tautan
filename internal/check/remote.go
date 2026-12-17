package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Remote checks web links. It asks each host for only a few pages at a time, waits as long as a
// host asks with Retry-After, and tries HEAD before GET so pages are not downloaded for nothing.
type Remote struct {
	Transport    http.RoundTripper // nil means http.DefaultTransport
	UserAgent    string
	Timeout      time.Duration // per request
	Concurrency  int           // requests in flight in total
	PerHost      int           // requests in flight to one host
	Retries      int           // extra tries after 429, 503 or a network error
	MaxRetryWait time.Duration // the longest Retry-After that is honoured
	// Headers are added to requests whose host matches the key exactly, e.g. a token for
	// api.github.com.
	Headers map[string]map[string]string
	// Accept lists extra status codes that count as working, e.g. 403 for a site that blocks
	// all automated requests.
	Accept []int
	// Anchors makes a link with a #fragment fetch the page and look for that id.
	Anchors bool
	// WarnRedirects reports permanent redirects (301, 308) as warnings, so the link can be updated.
	WarnRedirects bool
	Cache         *Cache

	// sleep is time.Sleep that stops early when ctx ends; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error

	initOnce sync.Once
	slots    chan struct{} // one per request in flight, to any host
	hostMu   sync.Mutex
	hosts    map[string]*hostState
}

// hostState limits the requests to one host.
type hostState struct {
	slots chan struct{} // one per request in flight to this host

	mu    sync.Mutex
	pause time.Time // no new request to this host before this time, after a 429 or 503
}

// CheckAll checks every URL once and returns the verdicts by URL. Requests wait for a free
// slot for their host before they take one of the Concurrency slots, so many links to one slow
// host don't hold up the others. done, when set, is called as each verdict arrives.
func (r *Remote) CheckAll(ctx context.Context, urls []string, done func(string, Result)) map[string]Result {
	// Unless fragments are checked, links to different parts of one page share one request.
	same := map[string][]string{}
	var keys []string
	for _, u := range unique(urls) {
		key := u
		if !r.Anchors {
			key, _, _ = strings.Cut(u, "#")
		}
		if _, ok := same[key]; !ok {
			keys = append(keys, key)
		}
		same[key] = append(same[key], u)
	}
	results := make(map[string]Result, len(urls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, key := range keys {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			res := r.Check(ctx, key)
			if ctx.Err() != nil && res.Status != OK {
				return // interrupted: no verdict
			}
			for _, u := range same[key] {
				mu.Lock()
				results[u] = res
				mu.Unlock()
				if done != nil {
					done(u, res)
				}
			}
		}(key)
	}
	wg.Wait()
	return results
}

// Check checks one URL.
func (r *Remote) Check(ctx context.Context, raw string) Result {
	if r.Cache != nil {
		if res, ok := r.Cache.Get(raw); ok {
			return res
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Result{Status: Broken, Reason: "not a valid URL"}
	}
	fragment := u.Fragment
	u.Fragment = ""

	host := r.host(strings.ToLower(u.Host)) // host names are not case-sensitive
	select {
	case host.slots <- struct{}{}:
	case <-ctx.Done():
		return Result{Status: Skipped, Reason: "cancelled"}
	}
	defer func() { <-host.slots }()

	res := r.checkURL(ctx, host, u, fragment)
	if r.Cache != nil && res.Status == OK {
		r.Cache.Put(raw, res)
	}
	return res
}

func (r *Remote) checkURL(ctx context.Context, host *hostState, u *url.URL, fragment string) Result {
	method := http.MethodHead
	if fragment != "" && r.Anchors && checkableFragment(u, fragment) {
		method = http.MethodGet
	}
	var last Result
	waited := false // this request just waited as long as the host asked
	for attempt := 0; attempt <= r.Retries; attempt++ {
		if !waited {
			if err := r.waitForHost(ctx, host); err != nil {
				return Result{Status: Skipped, Reason: "cancelled"}
			}
		}
		waited = false
		resp, redirects, err := r.fetch(ctx, &method, u)
		if err != nil {
			last = Result{Status: Broken, Reason: describeError(err)}
			if ctx.Err() != nil || !temporary(err) {
				return last
			}
			if attempt == r.Retries || r.wait(ctx, backoff(attempt)) != nil {
				return last
			}
			continue
		}

		code := resp.StatusCode
		if (code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable) && !r.accepted(code) {
			wait, ok := retryAfter(resp.Header.Get("Retry-After"), time.Now())
			drain(resp)
			last = Result{Status: Warning, Code: code, Reason: statusText(code)}
			if code == http.StatusServiceUnavailable {
				last.Status = Broken
			}
			if !ok {
				wait = backoff(attempt)
			}
			if r.MaxRetryWait > 0 && wait > r.MaxRetryWait {
				last.Reason += fmt.Sprintf(" (asked to wait %s)", wait.Round(time.Second))
				return last
			}
			if attempt == r.Retries {
				return last
			}
			// Hold back every request to this host, not just this one.
			host.pauseFor(wait)
			if r.wait(ctx, wait) != nil {
				return last
			}
			waited = true
			continue
		}
		return r.verdict(resp, u, fragment, redirects)
	}
	return last
}

// fetch sends one request. Many servers answer HEAD wrongly (405, 404, 403, 400...), so any
// answer but success or a request to slow down is asked again with GET, and method becomes GET
// for later tries.
func (r *Remote) fetch(ctx context.Context, method *string, u *url.URL) (*http.Response, []int, error) {
	resp, redirects, err := r.do(ctx, *method, u)
	if err != nil || *method != http.MethodHead {
		return resp, redirects, err
	}
	if code := resp.StatusCode; success(code) || code == http.StatusTooManyRequests ||
		code == http.StatusServiceUnavailable {
		return resp, redirects, nil
	}
	drain(resp)
	*method = http.MethodGet
	return r.do(ctx, *method, u)
}

func (r *Remote) verdict(resp *http.Response, u *url.URL, fragment string, redirects []int) Result {
	defer drain(resp)
	code := resp.StatusCode
	res := Result{Code: code}
	if final := resp.Request.URL.String(); final != u.String() {
		res.RedirectedTo = final
	}

	switch {
	case success(code) || r.accepted(code):
		res.Status = OK
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		res.Status = Warning
		res.Reason = statusText(code) + ": the site wants a login or blocks automated requests"
		return res
	default:
		res.Status = Broken
		res.Reason = statusText(code)
		return res
	}

	if r.WarnRedirects && len(redirects) > 0 && (redirects[0] == http.StatusMovedPermanently ||
		redirects[0] == http.StatusPermanentRedirect) {
		res.Status = Warning
		res.Reason = "moved permanently, update the link"
	}

	if fragment != "" && r.Anchors && resp.Request.Method == http.MethodGet && isHTML(resp) &&
		checkableFragment(u, fragment) {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
		if !hasAnchor(body, fragment) {
			// Some pages build their headings with JavaScript, so this is not proof of a break.
			res.Status = Warning
			res.Reason = fmt.Sprintf("no anchor #%s on the page", fragment)
		}
	}
	return res
}

// do sends one request once a slot is free. The slot is held until the response body is
// closed, and the timeout starts only once the request has its slot.
func (r *Remote) do(ctx context.Context, method string, u *url.URL) (*http.Response, []int, error) {
	r.init()
	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	release := func() { cancel(); <-r.slots }
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		release()
		return nil, nil, err
	}
	r.setHeaders(req)

	var redirects []int
	client := &http.Client{
		Transport: r.Transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if next.Response != nil {
				redirects = append(redirects, next.Response.StatusCode)
			}
			r.setHeaders(next)
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		release()
		return nil, redirects, err
	}
	resp.Body = &releaseOnClose{ReadCloser: resp.Body, release: release}
	return resp, redirects, nil
}

// setHeaders sets the User-Agent, Accept and the headers configured for the request's host.
// A redirect starts with a copy of the first request's headers, so the headers configured for
// any other host are removed first: a token for one host must not follow a redirect to another.
func (r *Remote) setHeaders(req *http.Request) {
	host := req.URL.Hostname()
	for h, headers := range r.Headers {
		if !strings.EqualFold(h, host) {
			for k := range headers {
				req.Header.Del(k)
			}
		}
	}
	ua := r.UserAgent
	if ua == "" {
		ua = "ferret (link checker)"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	for h, headers := range r.Headers {
		if strings.EqualFold(h, host) {
			for k, v := range headers {
				req.Header.Set(k, v)
			}
		}
	}
}

// releaseOnClose ends a request's context and frees its slot once its body is closed.
type releaseOnClose struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (c *releaseOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.once.Do(c.release)
	return err
}

func (r *Remote) init() {
	r.initOnce.Do(func() {
		r.slots = make(chan struct{}, max(1, r.Concurrency))
		r.hosts = map[string]*hostState{}
	})
}

func (r *Remote) host(name string) *hostState {
	r.init()
	r.hostMu.Lock()
	defer r.hostMu.Unlock()
	h, ok := r.hosts[name]
	if !ok {
		h = &hostState{slots: make(chan struct{}, max(1, r.PerHost))}
		r.hosts[name] = h
	}
	return h
}

func (h *hostState) pauseFor(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if until := time.Now().Add(d); until.After(h.pause) {
		h.pause = until
	}
}

// waitForHost waits while the host has asked for a pause.
func (r *Remote) waitForHost(ctx context.Context, h *hostState) error {
	h.mu.Lock()
	d := time.Until(h.pause)
	h.mu.Unlock()
	if d <= 0 {
		return ctx.Err()
	}
	return r.wait(ctx, d)
}

func (r *Remote) wait(ctx context.Context, d time.Duration) error {
	if r.sleep != nil {
		return r.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Remote) timeout() time.Duration {
	if r.Timeout <= 0 {
		return 15 * time.Second
	}
	return r.Timeout
}

func (r *Remote) accepted(code int) bool {
	for _, c := range r.Accept {
		if c == code {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------------------------

func success(code int) bool { return code >= 200 && code < 300 }

func statusText(code int) string {
	if t := http.StatusText(code); t != "" {
		return fmt.Sprintf("%d %s", code, t)
	}
	return strconv.Itoa(code)
}

func backoff(attempt int) time.Duration {
	return time.Duration(1<<min(attempt, 5)) * time.Second
}

// retryAfter reads a Retry-After header, which is either seconds or an HTTP date.
func retryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d, true
		}
		return 0, true
	}
	return 0, false
}

func temporary(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsTemporary || dnsErr.IsTimeout
	}
	return !strings.Contains(err.Error(), "too many redirects") &&
		!strings.Contains(err.Error(), "certificate") &&
		!strings.Contains(err.Error(), "unsupported protocol")
}

func describeError(err error) string {
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		return "host not found"
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return "timed out"
	case isRefused(err):
		return "connection refused"
	case strings.Contains(err.Error(), "too many redirects"):
		return "too many redirects"
	case strings.Contains(err.Error(), "certificate"):
		return "TLS certificate problem"
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	return msg
}

func drain(resp *http.Response) {
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
	_ = resp.Body.Close()
}

func isHTML(resp *http.Response) bool {
	return strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "html")
}

var idAttr = regexp.MustCompile(`(?i)\s(?:id|name)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// hasAnchor looks for an element with the given id or name, or GitHub's "user-content-" form.
func hasAnchor(body []byte, fragment string) bool {
	if f, err := url.PathUnescape(fragment); err == nil {
		fragment = f
	}
	want := strings.ToLower(fragment)
	for _, m := range idAttr.FindAllSubmatch(body, -1) {
		v := strings.ToLower(string(m[1]) + string(m[2]) + string(m[3]))
		if v == want || v == "user-content-"+want {
			return true
		}
	}
	return false
}

// checkableFragment reports whether a fragment names an element that could be found in the
// page's HTML. GitHub's line fragments (#L10) and single-page-app routes (#/path, #!/path) are
// handled by scripts, and text fragments (#:~:text=) are not elements at all.
func checkableFragment(u *url.URL, fragment string) bool {
	if strings.HasPrefix(fragment, "/") || strings.HasPrefix(fragment, "!") || strings.HasPrefix(fragment, ":~:") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if (host == "github.com" || host == "gitlab.com" || host == "bitbucket.org") && lineFragment.MatchString(fragment) {
		return false
	}
	return true
}

var lineFragment = regexp.MustCompile(`^L\d+`)

func unique(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
