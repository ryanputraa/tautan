package check

import (
	"errors"
	"strings"
	"syscall"
)

// isRefused reports whether nothing was listening at the address. The error text differs by
// platform (Windows says the target machine "actively refused it"), so check the errno first.
func isRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || platformRefused(err) ||
		strings.Contains(err.Error(), "connection refused")
}
