//go:build !windows

package check

func platformRefused(error) bool { return false }
