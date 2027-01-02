package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

const (
	// AccessCookie is set on a protected environment's own hostname by the
	// ForwardAuth handshake. It never carries the GitHub token and is only
	// valid for that hostname.
	AccessCookie    = "verto_access"
	AccessCookieTTL = 8 * time.Hour
	// AccessTicketTTL bounds the one redirect that carries a login from the
	// central's hostname to the environment's hostname.
	AccessTicketTTL = time.Minute
)

// Access token purposes. The purpose is part of the MAC, so a ticket can
// never be replayed as a cookie (or as a UI session) and vice versa.
const (
	PurposeAccessCookie = "verto-access-cookie"
	PurposeAccessTicket = "verto-access-ticket"
)

// AccessClaims identify a user towards one environment hostname.
type AccessClaims struct {
	GitHubID int64  `json:"id"`
	Host     string `json:"h"`
	ReturnTo string `json:"r,omitempty"` // tickets only
	Exp      int64  `json:"e"`
	Nonce    string `json:"n,omitempty"` // tickets only: identifies the single use
}

func (s *Service) accessMAC(purpose, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(s.cfg.Secret))
	mac.Write([]byte(purpose + "\x00" + payload))
	return mac.Sum(nil)
}

// SignAccess signs claims for one purpose.
func (s *Service) SignAccess(purpose string, c AccessClaims) string {
	b, _ := json.Marshal(c)
	payload := base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + base64.RawURLEncoding.EncodeToString(s.accessMAC(purpose, payload))
}

// ParseAccess verifies a token's purpose, signature, hostname and expiry.
func (s *Service) ParseAccess(purpose, value, host string, now time.Time) (AccessClaims, bool) {
	if !s.Enabled() {
		return AccessClaims{}, false
	}
	payload, sig, ok := strings.Cut(value, ".")
	if !ok {
		return AccessClaims{}, false
	}
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(mac, s.accessMAC(purpose, payload)) {
		return AccessClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return AccessClaims{}, false
	}
	var c AccessClaims
	if err := json.Unmarshal(raw, &c); err != nil || c.GitHubID == 0 || c.Host != host || c.Exp <= now.Unix() {
		return AccessClaims{}, false
	}
	return c, true
}
