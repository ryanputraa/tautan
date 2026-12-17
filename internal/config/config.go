// Package config reads .ferret.json, the optional settings file at the repository root.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// FileName is the settings file ferret looks for in the working directory.
const FileName = ".ferret.json"

// Config holds every setting. Zero values mean "use the default".
type Config struct {
	// Ignore holds regular expressions; a link that matches any of them is not checked.
	Ignore []string `json:"ignore,omitempty"`
	// Exclude holds globs of files not to scan, like "CHANGELOG.md" or "docs/archive/**".
	Exclude []string `json:"exclude,omitempty"`
	// Root is the directory that links starting with "/" are resolved from.
	Root string `json:"root,omitempty"`

	Timeout      Duration `json:"timeout,omitempty"`
	Concurrency  int      `json:"concurrency,omitempty"`
	PerHost      int      `json:"perHost,omitempty"`
	Retries      *int     `json:"retries,omitempty"`
	MaxRetryWait Duration `json:"maxRetryWait,omitempty"`
	UserAgent    string   `json:"userAgent,omitempty"`
	// Headers are sent to one host each. Values may use ${ENV_VAR}, so tokens stay out of the file.
	Headers map[string]map[string]string `json:"headers,omitempty"`
	// Accept lists extra HTTP status codes that count as working.
	Accept []int `json:"accept,omitempty"`

	Anchors       *bool `json:"anchors,omitempty"`
	RemoteAnchors bool  `json:"remoteAnchors,omitempty"`
	WarnRedirects bool  `json:"warnRedirects,omitempty"`

	Cache    string   `json:"cache,omitempty"`
	CacheTTL Duration `json:"cacheTTL,omitempty"`
}

// Duration reads "10s" or "2h" from JSON.
type Duration time.Duration

// UnmarshalJSON reads a duration written as a string, such as "10s".
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`durations are strings like "10s" or "24h"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes the duration as a string, such as "10s".
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// Load reads the file at path. A misspelled setting is an error, so it does not pass silently.
func Load(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for host, h := range c.Headers {
		for k, v := range h {
			c.Headers[host][k] = expandEnv(v)
		}
	}
	return c, nil
}

// validate catches values that would make a run fail in a confusing way, or silently do
// something other than what was meant.
func (c Config) validate() error {
	for _, p := range c.Ignore {
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("ignore pattern %q: %w", p, err)
		}
	}
	switch {
	case c.Concurrency < 0, c.PerHost < 0:
		return errors.New("concurrency and perHost must be positive")
	case c.Retries != nil && *c.Retries < 0:
		return errors.New("retries must be 0 or more")
	case c.Timeout < 0, c.MaxRetryWait < 0, c.CacheTTL < 0:
		return errors.New("durations must be positive")
	}
	for _, code := range c.Accept {
		if code < 100 || code > 999 {
			return fmt.Errorf("accept: %d is not an HTTP status code", code)
		}
	}
	for host := range c.Headers {
		if strings.ContainsAny(host, "/:") {
			return fmt.Errorf("headers: %q should be a bare host name, like api.github.com", host)
		}
	}
	return nil
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnv replaces ${NAME} only, so a literal "$" in a header value is left alone.
func expandEnv(s string) string {
	return envRef.ReplaceAllStringFunc(s, func(m string) string {
		return os.Getenv(m[2 : len(m)-1])
	})
}

// Glob is a compiled exclude pattern.
type Glob struct{ re *regexp.Regexp }

// CompileGlob turns a pattern into a matcher for slash-separated paths relative to the root.
// "*" matches within one directory, "**" across directories, and "?" one character. A pattern
// with no slash matches a file or directory of that name anywhere, as in .gitignore.
func CompileGlob(pattern string) (Glob, error) {
	p := strings.TrimPrefix(strings.TrimSuffix(pattern, "/"), "./")
	anywhere := !strings.Contains(p, "/")
	p = strings.TrimPrefix(p, "/")
	var b strings.Builder
	b.WriteString("^")
	if anywhere {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(p); i++ {
		switch c := p[i]; c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				i++
				if i+1 < len(p) && p[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("(?:/.*)?$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return Glob{}, fmt.Errorf("exclude pattern %q: %w", pattern, err)
	}
	return Glob{re}, nil
}

// Match reports whether a relative, slash-separated path is excluded by the pattern.
func (g Glob) Match(path string) bool { return g.re.MatchString(path) }
