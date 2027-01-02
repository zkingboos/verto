package backup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// Encrypted archive layout:
//
//	magic (8) | version (1) | salt (16) | nonce (12) | AES-256-GCM(tar.gz)
//
// Everything before the ciphertext is authenticated as additional data. The
// Argon2id cost is fixed by the version byte and never read from the file, so
// an untrusted upload cannot choose how much memory or CPU is spent on it.
const (
	encMagic     = "VERTOENC"
	encVersion   = 1
	encSaltLen   = 16
	encNonceLen  = 12
	encHeaderLen = len(encMagic) + 1 + encSaltLen + encNonceLen

	argonTime    = 3
	argonMemory  = 64 << 10 // KiB
	argonThreads = 4
)

// IsEncrypted reports whether data starts with the encrypted archive magic.
func IsEncrypted(data []byte) bool {
	return bytes.HasPrefix(data, []byte(encMagic))
}

func newGCM(passphrase string, salt []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemory, argonThreads, 32))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Encrypt seals an archive with a key derived from passphrase.
func Encrypt(plain []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, ErrPassphraseRequired
	}
	out := make([]byte, encHeaderLen, encHeaderLen+len(plain)+16)
	n := copy(out, encMagic)
	out[n] = encVersion
	if _, err := rand.Read(out[n+1:]); err != nil {
		return nil, err
	}
	gcm, err := newGCM(passphrase, out[n+1:n+1+encSaltLen])
	if err != nil {
		return nil, err
	}
	return gcm.Seal(out, out[encHeaderLen-encNonceLen:encHeaderLen], plain, out[:encHeaderLen]), nil
}

// Decrypt opens an archive sealed by Encrypt.
func Decrypt(data []byte, passphrase string) ([]byte, error) {
	if !IsEncrypted(data) || len(data) < encHeaderLen {
		return nil, fmt.Errorf("%w: truncated encryption header", ErrInvalidArchive)
	}
	if v := data[len(encMagic)]; v != encVersion {
		return nil, fmt.Errorf("%w: unsupported encryption version %d", ErrInvalidArchive, v)
	}
	if passphrase == "" {
		return nil, ErrPassphraseRequired
	}
	header := data[:encHeaderLen]
	gcm, err := newGCM(passphrase, header[len(encMagic)+1:encHeaderLen-encNonceLen])
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, header[encHeaderLen-encNonceLen:], data[encHeaderLen:], header)
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	return plain, nil
}
