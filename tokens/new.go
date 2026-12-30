// Package tokens creates random tokens and hashes them for storage.
package tokens

import (
	"crypto/rand"
	"encoding/base64"
)

// New returns a random 32-byte token encoded as unpadded base64url.
func New() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
