package deploy

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

// NewToken generates a random Bearer token. It returns the plain token (to
// be handed out exactly once) and the sha256 hash (what gets stored).
func NewToken() (plain string, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	plain = "vt_" + hex.EncodeToString(b)
	return plain, HashToken(plain), nil
}

// HashToken hashes a plain token for storage/lookup.
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
