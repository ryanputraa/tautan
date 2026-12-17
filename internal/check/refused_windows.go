//go:build windows

package check

import (
	"errors"
	"syscall"
)

// wsaeconnrefused is WSAECONNREFUSED, which Winsock returns in place of ECONNREFUSED.
const wsaeconnrefused = syscall.Errno(10061)

func platformRefused(err error) bool { return errors.Is(err, wsaeconnrefused) }
