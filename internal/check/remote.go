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

	hostMu    sync.Mutex
	hostSlots map[string]chan struct{}
}

// CheckAll checks every URL once, at most Concurrency at a time, and returns the verdicts by
// URL. done, when set, is called as each verdict arrives.
func (r *Remote) CheckAll(ctx context.Context, urls []string, done func(string, Result)) map[string]Result {
	results := make(map[string]Result, len(urls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(1, r.Concurrency))

	for _, u := range unique(urls) {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			res := r.Check(ctx, u)
			mu.Lock()
			results[u] = res
			mu.Unlock()
			if done != nil {
				done(u, res)
			}
		}(u)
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

	release, err := r.acquireHost(ctx, u.Host)
	if err != nil {
		return Result{Status: Skipped, Reason: "cancelled"}
	}
	defer release()

	res := r.checkURL(ctx, u, fragment)
	if r.Cache != nil && res.Status == OK {
		r.Cache.Put(raw, res)
	}
	return res
}

func (r *Remote) checkURL(ctx context.Context, u *url.URL, fragment string) Result {
	method := http.MethodHead
	if fragment != "" && r.Anchors {
		method = http.MethodGet
	}
	var last Result
	for attempt := 0; attempt <= r.Retries; attempt++ {
		resp, redirects, err := r.do(ctx, method, u)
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
		// Many servers answer HEAD wrongly (405, 404, 403, 400...). Ask again with GET before
		// believing anything but success or a request to slow down.
		if method == http.MethodHead && !success(code) && code != http.StatusTooManyRequests &&
			code != http.StatusServiceUnavailable {
			drain(resp)
			method = http.MethodGet
			if resp, redirects, err = r.do(ctx, method, u); err != nil {
				last = Result{Status: Broken, Reason: describeError(err)}
				if ctx.Err() != nil || !temporary(err) {
					return last
				}
				if attempt == r.Retries || r.wait(ctx, backoff(attempt)) != nil {
					return last
				}
				continue
			}
			code = resp.StatusCode
		}

		if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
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
			if attempt == r.Retries || r.wait(ctx, wait) != nil {
				return last
			}
			continue
		}
		return r.verdict(resp, u, fragment, redirects)
	}
	return last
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

	if fragment != "" && r.Anchors && resp.Request.Method == http.MethodGet && isHTML(resp) {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
		if !hasAnchor(body, fragment) {
			// Some pages build their headings with JavaScript, so this is not proof of a break.
			res.Status = Warning
			res.Reason = fmt.Sprintf("no anchor #%s on the page", fragment)
		}
	}
	return res
}

func (r *Remote) do(ctx context.Context, method string, u *url.URL) (*http.Response, []int, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	ua := r.UserAgent
	if ua == "" {
		ua = "tautan (link checker)"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	r.addHeaders(req)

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
			r.addHeaders(next)
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return nil, redirects, err
	}
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, redirects, nil
}

func (r *Remote) addHeaders(req *http.Request) {
	for k, v := range r.Headers[req.URL.Hostname()] {
		req.Header.Set(k, v)
	}
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (r *Remote) acquireHost(ctx context.Context, host string) (func(), error) {
	r.hostMu.Lock()
	if r.hostSlots == nil {
		r.hostSlots = map[string]chan struct{}{}
	}
	slots, ok := r.hostSlots[host]
	if !ok {
		slots = make(chan struct{}, max(1, r.PerHost))
		r.hostSlots[host] = slots
	}
	r.hostMu.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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
	case strings.Contains(err.Error(), "connection refused"):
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
