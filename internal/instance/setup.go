package instance

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/zkingboos/verto/internal/store"
)

// Until the first administrator exists, every onboarding step, the restore
// included, needs the setup token that the server prints to its log. Only
// someone operating the server can therefore claim the instance. The token is
// deleted together with the claim.

// SetupCookie proves that the browser entered the setup token.
const SetupCookie = "verto_setup"

// ensureSetupToken returns the token shared by all replicas, creating and
// printing it the first time.
func (s *Service) ensureSetupToken(ctx context.Context, stored string) (string, error) {
	if stored != "" {
		return stored, nil
	}
	if err := s.q.InsertSettingIfAbsent(ctx, store.InsertSettingIfAbsentParams{Key: KeySetupToken, Value: rand.Text()}); err != nil {
		return "", fmt.Errorf("store setup token: %w", err)
	}
	token, err := s.q.GetSetting(ctx, KeySetupToken)
	if err != nil {
		return "", fmt.Errorf("load setup token: %w", err)
	}
	printSetupToken(token)
	return token, nil
}

func printSetupToken(token string) {
	log.Printf("SETUP REQUIRED: this instance has no administrator yet. Open /onboarding and enter the setup token: %s", token)
}

// AnnounceSetup prints the setup token while the instance is unclaimed. Call
// it at startup, so that it is always near the end of the log.
func (s *Service) AnnounceSetup(ctx context.Context) error {
	db, err := s.settings(ctx)
	if err != nil {
		return err
	}
	st, err := s.Load(ctx) // prints a newly created token itself
	if err == nil && st.OnboardingOpen && db[KeySetupToken] != "" {
		printSetupToken(st.setupToken)
	}
	return err
}

// CheckSetupToken compares a token typed by the operator.
func (s State) CheckSetupToken(token string) bool {
	return s.setupToken != "" && hmac.Equal([]byte(strings.TrimSpace(token)), []byte(s.setupToken))
}

// SetupCookieValue is derived from the token, so it stops working with it.
func (s State) SetupCookieValue() string {
	mac := hmac.New(sha256.New, []byte(s.setupToken))
	mac.Write([]byte(SetupCookie))
	return hex.EncodeToString(mac.Sum(nil))
}

// SetupUnlocked reports whether the request may run first-access setup.
func (s State) SetupUnlocked(r *http.Request) bool {
	c, err := r.Cookie(SetupCookie)
	return err == nil && s.OnboardingOpen && s.setupToken != "" && hmac.Equal([]byte(c.Value), []byte(s.SetupCookieValue()))
}
