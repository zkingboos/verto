package deploy

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

// NewToken gera um token Bearer aleatório. Devolve o token em claro (para
// entregar uma única vez) e o hash sha256 (o que fica gravado no banco).
func NewToken() (plain string, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	plain = "vt_" + hex.EncodeToString(b)
	return plain, HashToken(plain), nil
}

// HashToken hasheia um token em claro pro armazenamento/lookup.
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
