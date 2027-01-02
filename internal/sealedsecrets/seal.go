// Package sealedsecrets changes one key of a Bitnami SealedSecret through a
// GitHub pull request. Verto never edits the cluster Secret: it finds the
// SealedSecret's current ciphertext in the repository, replaces only that
// string, and opens a PR that the owner merges and deploys like any change.
//
// The plaintext value is sealed in the operator's browser with the
// controller's public certificate, so it never reaches the central, its
// database, its command queue, its logs or the audit trail. This package
// holds the pieces the central needs: the sealing format (used to validate
// what the browser sends and to test against a real controller), the
// repository search/replace/insert logic, and the GitHub client.
package sealedsecrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Annotations the controller reads from a SealedSecret's metadata to decide
// the sealing scope (absent both: strict).
const (
	AnnotationClusterWide   = "sealedsecrets.bitnami.com/cluster-wide"
	AnnotationNamespaceWide = "sealedsecrets.bitnami.com/namespace-wide"
)

// Scope is how tightly a ciphertext is bound to where it may be unsealed.
type Scope string

const (
	// ScopeStrict binds the ciphertext to namespace and name (the default).
	ScopeStrict Scope = "strict"
	// ScopeNamespaceWide binds it to the namespace only.
	ScopeNamespaceWide Scope = "namespace-wide"
	// ScopeClusterWide binds it to nothing: any namespace, any name.
	ScopeClusterWide Scope = "cluster-wide"
)

// ScopeFromAnnotations reads the scope the way the controller does
// (cluster-wide wins over namespace-wide).
func ScopeFromAnnotations(annotations map[string]string) Scope {
	if annotations[AnnotationClusterWide] == "true" {
		return ScopeClusterWide
	}
	if annotations[AnnotationNamespaceWide] == "true" {
		return ScopeNamespaceWide
	}
	return ScopeStrict
}

// Label is the RSA-OAEP label the controller requires for the scope, so a
// ciphertext only opens where it was meant to.
func Label(scope Scope, namespace, name string) []byte {
	switch scope {
	case ScopeClusterWide:
		return []byte{}
	case ScopeNamespaceWide:
		return []byte(namespace)
	default:
		return []byte(namespace + "/" + name)
	}
}

// Cert is the controller's public certificate.
type Cert struct {
	Public *rsa.PublicKey
	// SPKI is the DER SubjectPublicKeyInfo, what WebCrypto imports.
	SPKI []byte
	// Fingerprint identifies the key (hex SHA-256 of SPKI).
	Fingerprint string
}

// ParseCert reads the PEM certificate served at /v1/cert.pem by the
// controller. Only RSA keys are supported, like the controller itself.
func ParseCert(pemBytes []byte) (Cert, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return Cert{}, errors.New("controller certificate: no PEM block found")
	}
	crt, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return Cert{}, fmt.Errorf("controller certificate: %w", err)
	}
	pub, ok := crt.PublicKey.(*rsa.PublicKey)
	if !ok {
		return Cert{}, errors.New("controller certificate: not an RSA key")
	}
	sum := sha256.Sum256(crt.RawSubjectPublicKeyInfo)
	return Cert{Public: pub, SPKI: crt.RawSubjectPublicKeyInfo, Fingerprint: fmt.Sprintf("%x", sum)}, nil
}

// Seal encrypts plaintext like kubeseal: a random AES-256 session key sealed
// with RSA-OAEP(SHA-256, label), then the value under AES-GCM with a zero
// nonce (safe: the session key is used once). The output is
// len(rsa)(2 bytes, big endian) || rsa ciphertext || aes-gcm ciphertext,
// base64 encoded. The browser implements the same format with WebCrypto;
// this version exists for tests and for checking it against a real controller.
func Seal(rnd io.Reader, pub *rsa.PublicKey, plaintext, label []byte) (string, error) {
	if rnd == nil {
		rnd = rand.Reader
	}
	session := make([]byte, 32)
	if _, err := io.ReadFull(rnd, session); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(session)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rnd, pub, session, label)
	if err != nil {
		return "", err
	}
	out := make([]byte, 2, 2+len(wrapped)+len(plaintext)+gcm.Overhead())
	binary.BigEndian.PutUint16(out, uint16(len(wrapped)))
	out = append(out, wrapped...)
	out = gcm.Seal(out, make([]byte, gcm.NonceSize()), plaintext, nil)
	return base64.StdEncoding.EncodeToString(out), nil
}

// MaxCiphertextLen bounds what is accepted from a client (a 4096-bit key and
// a 64 KiB value fit well below it).
const MaxCiphertextLen = 128 << 10

// ValidateCiphertext checks that s has the structure of a value sealed for
// pub: valid base64 whose first two bytes give the RSA block length of the
// controller's key, followed by a non-empty AES-GCM payload. It cannot prove
// the value decrypts (only the controller's private key can), but it rejects
// anything that is not shaped like a sealed value, notably a plaintext sent
// by mistake, before it can reach a repository.
func ValidateCiphertext(s string, pub *rsa.PublicKey) error {
	if s == "" {
		return errors.New("ciphertext is empty")
	}
	if len(s) > MaxCiphertextLen {
		return errors.New("ciphertext is too large")
	}
	if strings.TrimSpace(s) != s || strings.ContainsAny(s, " \t\r\n\"'\\") {
		return errors.New("ciphertext must be a single base64 token")
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return errors.New("ciphertext is not valid base64")
	}
	if len(raw) < 2 {
		return errors.New("ciphertext is too short")
	}
	want := pub.Size()
	if int(binary.BigEndian.Uint16(raw)) != want {
		return errors.New("ciphertext was not sealed with the controller's current key")
	}
	const gcmTag = 16
	if len(raw) <= 2+want+gcmTag {
		return errors.New("ciphertext is too short")
	}
	return nil
}

var (
	keyNamePattern = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)
	dns1123Label   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	dns1123Name    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
)

// ValidateKeyName checks a Secret data key (what Kubernetes accepts).
func ValidateKeyName(key string) error {
	if key == "" {
		return errors.New("key is required")
	}
	if len(key) > 253 || !keyNamePattern.MatchString(key) || key == "." || key == ".." {
		return errors.New("key may only contain letters, digits, '-', '_' and '.' (max 253 characters)")
	}
	return nil
}

// ValidateObjectName checks a Kubernetes object name.
func ValidateObjectName(name string) error {
	if name == "" || len(name) > 253 || !dns1123Name.MatchString(name) {
		return errors.New("invalid secret name")
	}
	return nil
}

// ValidateNamespace checks a Kubernetes namespace.
func ValidateNamespace(ns string) error {
	if ns == "" || len(ns) > 63 || !dns1123Label.MatchString(ns) {
		return errors.New("invalid namespace")
	}
	return nil
}
