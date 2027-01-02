// Package oidc verifies GitHub Actions OIDC JWTs against a JWKS endpoint
// and matches verified claims against Verto trust policy constraints.
package oidc

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	DefaultIssuer          = "https://token.actions.githubusercontent.com"
	DefaultJWKSURL         = "https://token.actions.githubusercontent.com/.well-known/jwks"
	DefaultCacheTTL        = 15 * time.Minute
	DefaultRefreshCooldown = 30 * time.Second
	DefaultClockSkew       = 30 * time.Second
)

var (
	ErrNotConfigured     = errors.New("oidc verifier audience is not configured")
	ErrMalformedToken    = errors.New("malformed oidc jwt")
	ErrUnsupportedAlg    = errors.New("unsupported jwt signing algorithm")
	ErrUnknownKey        = errors.New("unknown jwt signing key")
	ErrInvalidSignature  = errors.New("invalid jwt signature")
	ErrInvalidIssuer     = errors.New("invalid jwt issuer")
	ErrInvalidAudience   = errors.New("invalid jwt audience")
	ErrTokenExpired      = errors.New("oidc jwt expired")
	ErrTokenNotYetValid  = errors.New("oidc jwt not yet valid")
	ErrMissingRepository = errors.New("oidc jwt missing valid repository claim")
)

// Config configures the GitHub Actions OIDC JWT verifier.
type Config struct {
	Issuer          string
	JWKSURL         string
	Audience        string
	HTTPClient      *http.Client
	CacheTTL        time.Duration
	RefreshCooldown time.Duration
	ClockSkew       time.Duration
	Now             func() time.Time
}

// Claims holds the verified GitHub Actions OIDC claims used for deploy
// authorization and audit logging.
type Claims struct {
	Subject         string
	Issuer          string
	Audience        []string
	Repository      string
	RepositoryOwner string
	Ref             string
	Environment     string
	Actor           string
	SHA             string
	RunID           string
	JobWorkflowRef  string
}

// Verifier validates GitHub Actions OIDC JWTs against a cached JWKS keyset.
type Verifier struct {
	issuer    string
	audience  string
	clockSkew time.Duration
	now       func() time.Time
	jwks      *jwksCache
}

// NewVerifier creates an OIDC JWT verifier with safe defaults.
func NewVerifier(cfg Config) *Verifier {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = DefaultIssuer
	}
	jwksURL := strings.TrimSpace(cfg.JWKSURL)
	if jwksURL == "" {
		jwksURL = DefaultJWKSURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	cooldown := cfg.RefreshCooldown
	if cooldown <= 0 {
		cooldown = DefaultRefreshCooldown
	}
	skew := cfg.ClockSkew
	if skew <= 0 {
		skew = DefaultClockSkew
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Verifier{
		issuer:    issuer,
		audience:  normalizeAudience(cfg.Audience),
		clockSkew: skew,
		now:       nowFn,
		jwks:      newJWKSCache(jwksURL, client, ttl, cooldown, nowFn),
	}
}

// LooksLikeJWT reports whether a Bearer token has the compact 3-segment JWS
// structure (and is not a static Verto deploy token).
func LooksLikeJWT(token string) bool {
	if strings.HasPrefix(token, "vt_") {
		return false
	}
	return strings.Count(token, ".") == 2
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type jwtAudience []string

func (a *jwtAudience) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*a = jwtAudience{single}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(data, &multi); err == nil {
		*a = jwtAudience(multi)
		return nil
	}
	return errors.New("aud must be string or array of strings")
}

type jwtPayload struct {
	Sub             string      `json:"sub"`
	Iss             string      `json:"iss"`
	Aud             jwtAudience `json:"aud"`
	Exp             *int64      `json:"exp"`
	Nbf             *int64      `json:"nbf"`
	Iat             *int64      `json:"iat"`
	Repository      string      `json:"repository"`
	RepositoryOwner string      `json:"repository_owner"`
	Ref             string      `json:"ref"`
	Environment     string      `json:"environment"`
	Actor           string      `json:"actor"`
	SHA             string      `json:"sha"`
	RunID           string      `json:"run_id"`
	JobWorkflowRef  string      `json:"job_workflow_ref"`
}

// Verify parses and cryptographically verifies a GitHub Actions OIDC JWT.
func (v *Verifier) Verify(ctx context.Context, rawToken string) (Claims, error) {
	if v.audience == "" {
		return Claims{}, ErrNotConfigured
	}

	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return Claims{}, ErrMalformedToken
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: invalid header encoding", ErrMalformedToken)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return Claims{}, fmt.Errorf("%w: invalid header json", ErrMalformedToken)
	}

	hashAlg, ok := allowedRSAAlgorithm(hdr.Alg)
	if !ok {
		return Claims{}, fmt.Errorf("%w: %q", ErrUnsupportedAlg, hdr.Alg)
	}
	if strings.TrimSpace(hdr.Kid) == "" {
		return Claims{}, fmt.Errorf("%w: missing kid", ErrMalformedToken)
	}

	key, err := v.jwks.GetKey(ctx, hdr.Kid)
	if err != nil {
		return Claims{}, err
	}
	if key.alg != "" && key.alg != hdr.Alg {
		return Claims{}, fmt.Errorf("%w: token alg %q does not match jwk alg %q", ErrUnsupportedAlg, hdr.Alg, key.alg)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: invalid signature encoding", ErrMalformedToken)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	digest := hashDigest(hashAlg, signingInput)
	if err := rsa.VerifyPKCS1v15(key.pub, hashAlg, digest, sigBytes); err != nil {
		return Claims{}, ErrInvalidSignature
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: invalid payload encoding", ErrMalformedToken)
	}
	var payload jwtPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return Claims{}, fmt.Errorf("%w: invalid payload json", ErrMalformedToken)
	}

	iss := strings.TrimRight(strings.TrimSpace(payload.Iss), "/")
	if iss == "" || iss != v.issuer {
		return Claims{}, fmt.Errorf("%w: got %q", ErrInvalidIssuer, payload.Iss)
	}

	now := v.now().UTC()
	if payload.Exp == nil {
		return Claims{}, fmt.Errorf("%w: missing exp", ErrTokenExpired)
	}
	if now.After(time.Unix(*payload.Exp, 0).Add(v.clockSkew)) {
		return Claims{}, ErrTokenExpired
	}
	if payload.Nbf != nil && now.Add(v.clockSkew).Before(time.Unix(*payload.Nbf, 0)) {
		return Claims{}, ErrTokenNotYetValid
	}
	if payload.Iat != nil && now.Add(v.clockSkew).Before(time.Unix(*payload.Iat, 0)) {
		return Claims{}, ErrTokenNotYetValid
	}

	if !audienceMatches(payload.Aud, v.audience) {
		return Claims{}, ErrInvalidAudience
	}

	repo, err := NormalizeRepository(payload.Repository)
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrMissingRepository, err)
	}

	return Claims{
		Subject:         strings.TrimSpace(payload.Sub),
		Issuer:          iss,
		Audience:        []string(payload.Aud),
		Repository:      repo,
		RepositoryOwner: strings.TrimSpace(payload.RepositoryOwner),
		Ref:             strings.TrimSpace(payload.Ref),
		Environment:     strings.TrimSpace(payload.Environment),
		Actor:           strings.TrimSpace(payload.Actor),
		SHA:             strings.TrimSpace(payload.SHA),
		RunID:           strings.TrimSpace(payload.RunID),
		JobWorkflowRef:  strings.TrimSpace(payload.JobWorkflowRef),
	}, nil
}

func allowedRSAAlgorithm(alg string) (crypto.Hash, bool) {
	switch alg {
	case "RS256":
		return crypto.SHA256, true
	case "RS384":
		return crypto.SHA384, true
	case "RS512":
		return crypto.SHA512, true
	default:
		return 0, false
	}
}

func hashDigest(h crypto.Hash, data []byte) []byte {
	switch h {
	case crypto.SHA256:
		sum := sha256.Sum256(data)
		return sum[:]
	case crypto.SHA384:
		sum := sha512.Sum384(data)
		return sum[:]
	case crypto.SHA512:
		sum := sha512.Sum512(data)
		return sum[:]
	default:
		panic("unsupported hash")
	}
}

func normalizeAudience(aud string) string {
	return strings.TrimRight(strings.TrimSpace(aud), "/")
}

func audienceMatches(auds []string, expected string) bool {
	if expected == "" || len(auds) == 0 {
		return false
	}
	for _, a := range auds {
		if normalizeAudience(a) == expected {
			return true
		}
	}
	return false
}

// NormalizeRepository validates and normalizes a GitHub "owner/repo" string.
func NormalizeRepository(raw string) (string, error) {
	repo := strings.TrimSpace(raw)
	if repo == "" {
		return "", errors.New("repository is required")
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("repository %q must be in owner/repo format", raw)
	}
	for _, seg := range parts {
		if seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return "", fmt.Errorf("repository %q contains invalid path segment %q", raw, seg)
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return "", fmt.Errorf("repository %q contains invalid character %q", raw, r)
			}
		}
	}
	return strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1]), nil
}

// MatchPattern performs safe, non-backtracking wildcard matching where '*'
// matches zero or more characters (including '/') and '?' matches any single
// character. An empty pattern matches any value.
func MatchPattern(pattern, value string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return true
	}
	p, v := 0, 0
	starIdx, matchIdx := -1, 0
	for v < len(value) {
		if p < len(pattern) && (pattern[p] == '?' || pattern[p] == value[v]) {
			p++
			v++
		} else if p < len(pattern) && pattern[p] == '*' {
			starIdx = p
			matchIdx = v
			p++
		} else if starIdx != -1 {
			p = starIdx + 1
			matchIdx++
			v = matchIdx
		} else {
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
