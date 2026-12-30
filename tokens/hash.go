package tokens

import (
	"crypto/sha256"
	"encoding/hex"
)

// Hash returns the lowercase hexadecimal SHA-256 digest of token.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
