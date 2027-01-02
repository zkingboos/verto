package oidc

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

const (
	maxJWKSBodyBytes = 1 << 20 // 1 MiB
	minRSABits       = 2048
)

type jwkKey struct {
	kid string
	alg string
	pub *rsa.PublicKey
}

type jwksCache struct {
	url             string
	client          *http.Client
	ttl             time.Duration
	refreshCooldown time.Duration
	now             func() time.Time

	mu                 sync.Mutex
	keys               map[string]jwkKey
	fetchedAt          time.Time
	lastRefreshAttempt time.Time
	lastErr            error
	inFlight           chan struct{}
}

func newJWKSCache(url string, client *http.Client, ttl, cooldown time.Duration, now func() time.Time) *jwksCache {
	return &jwksCache{
		url:             url,
		client:          client,
		ttl:             ttl,
		refreshCooldown: cooldown,
		now:             now,
	}
}

func (c *jwksCache) GetKey(ctx context.Context, kid string) (jwkKey, error) {
	for {
		c.mu.Lock()
		now := c.now()
		cacheValid := c.keys != nil && now.Sub(c.fetchedAt) < c.ttl
		if cacheValid {
			if k, ok := c.keys[kid]; ok {
				c.mu.Unlock()
				return k, nil
			}
		}

		// If another goroutine is already refreshing JWKS, wait context-aware
		// for it to finish and then re-evaluate the cache/cooldown state.
		if ch := c.inFlight; ch != nil {
			c.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return jwkKey{}, ctx.Err()
			}
		}

		// Enforce refreshCooldown unconditionally across healthy-cache unknown
		// kid, cold-cache errors, and expired-cache errors to prevent DoS
		// amplification against the JWKS endpoint.
		if !c.lastRefreshAttempt.IsZero() && now.Sub(c.lastRefreshAttempt) < c.refreshCooldown {
			lastErr := c.lastErr
			c.mu.Unlock()
			if cacheValid {
				return jwkKey{}, ErrUnknownKey
			}
			if lastErr != nil {
				return jwkKey{}, fmt.Errorf("fetch jwks (cooldown): %w", lastErr)
			}
			return jwkKey{}, ErrUnknownKey
		}

		ch := make(chan struct{})
		c.inFlight = ch
		c.lastRefreshAttempt = now
		c.mu.Unlock()

		keys, err := c.fetch(ctx)

		c.mu.Lock()
		if err == nil {
			c.keys = keys
			c.fetchedAt = c.now()
			c.lastErr = nil
		} else {
			c.lastErr = err
		}
		c.inFlight = nil
		close(ch)
		var (
			k  jwkKey
			ok bool
		)
		if err == nil {
			k, ok = c.keys[kid]
		}
		c.mu.Unlock()

		if err != nil {
			return jwkKey{}, fmt.Errorf("fetch jwks: %w", err)
		}
		if !ok {
			return jwkKey{}, ErrUnknownKey
		}
		return k, nil
	}
}

type jwksDocument struct {
	Keys []rawJWK `json:"keys"`
}

type rawJWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (c *jwksCache) fetch(ctx context.Context) (map[string]jwkKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBodyBytes))
	if err != nil {
		return nil, err
	}

	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode jwks json: %w", err)
	}

	keys := make(map[string]jwkKey, len(doc.Keys))
	for _, raw := range doc.Keys {
		if raw.Kid == "" || raw.Kty != "RSA" {
			continue
		}
		if raw.Use != "" && raw.Use != "sig" {
			continue
		}
		pub, err := parseRSAPublicKey(raw.N, raw.E)
		if err != nil {
			continue
		}
		keys[raw.Kid] = jwkKey{
			kid: raw.Kid,
			alg: raw.Alg,
			pub: pub,
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks contained no usable RSA signing keys")
	}
	return keys, nil
}

func parseRSAPublicKey(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil || len(nBytes) == 0 {
		return nil, errors.New("invalid rsa modulus")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
		return nil, errors.New("invalid rsa exponent")
	}
	n := new(big.Int).SetBytes(nBytes)
	if n.BitLen() < minRSABits {
		return nil, errors.New("rsa key too small")
	}
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() {
		return nil, errors.New("rsa exponent out of range")
	}
	e := int(eBig.Int64())
	if e < 3 || e%2 == 0 {
		return nil, errors.New("invalid rsa exponent value")
	}
	return &rsa.PublicKey{N: n, E: e}, nil
}
