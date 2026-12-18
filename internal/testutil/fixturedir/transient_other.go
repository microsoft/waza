//go:build !windows

package fixturedir

func sharingViolation(error) bool { return false }
