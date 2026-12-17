package check

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

func TestIsRefused(t *testing.T) {
	wrapped := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	if !isRefused(wrapped) {
		t.Fatalf("errno ECONNREFUSED not seen as refused: %v", wrapped)
	}
	if isRefused(errors.New("no such host")) {
		t.Fatal("unrelated error seen as refused")
	}
}
