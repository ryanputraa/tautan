// Package check decides whether link destinations lead anywhere: files and headings in the
// repository, and pages on the web.
package check

// Status is the verdict on one destination.
type Status string

// The verdicts a check can reach.
const (
	OK      Status = "ok"
	Broken  Status = "broken"  // fails the run
	Warning Status = "warning" // reported, fails the run only with --strict
	Skipped Status = "skipped" // not checked: ignored, mailto:, offline mode and the like
)

// Result is what checking one destination found.
type Result struct {
	Status Status `json:"status"`
	// Code is the final HTTP status for web links, 0 otherwise.
	Code int `json:"code,omitempty"`
	// Reason says what went wrong, in a few words, or why the link was skipped.
	Reason string `json:"reason,omitempty"`
	// RedirectedTo is set when the request ended at a different address.
	RedirectedTo string `json:"redirected_to,omitempty"`
	// Fix is the link as it was probably meant, for a typo, a wrong letter case or a renamed
	// heading.
	Fix string `json:"fix,omitempty"`
	// Cached is true when the verdict came from the cache file instead of a request.
	Cached bool `json:"cached,omitempty"`
}
