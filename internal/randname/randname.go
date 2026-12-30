// Package randname generates random components for Waza-owned names.
package randname

import (
	"crypto/rand"
	"strings"
)

// Text returns 26 random lowercase base32 characters (128 bits). Uppercase
// rand.Text output can contain "AKIA" and match the case-sensitive default
// snapshot rule aws_access_key, which rejects or redacts the name (#1609).
func Text() string {
	return strings.ToLower(rand.Text())
}
