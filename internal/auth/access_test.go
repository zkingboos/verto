package auth

import (
	"testing"
	"time"
)

func TestAccessTokensAreBoundToPurposeHostAndTime(t *testing.T) {
	svc := NewService(Config{ClientID: "id", ClientSecret: "secret", Secret: "key"})
	now := time.Unix(1_700_000_000, 0)
	claims := AccessClaims{GitHubID: 7, Host: "app.example.com", Exp: now.Add(time.Minute).Unix()}
	ticket := svc.SignAccess(PurposeAccessTicket, claims)

	if got, ok := svc.ParseAccess(PurposeAccessTicket, ticket, "app.example.com", now); !ok || got != claims {
		t.Fatalf("valid ticket rejected: %+v %v", got, ok)
	}
	if _, ok := svc.ParseAccess(PurposeAccessCookie, ticket, "app.example.com", now); ok {
		t.Error("ticket accepted as cookie")
	}
	if _, ok := svc.ParseAccess(PurposeAccessTicket, ticket, "other.example.com", now); ok {
		t.Error("ticket accepted for another host")
	}
	if _, ok := svc.ParseAccess(PurposeAccessTicket, ticket, "app.example.com", now.Add(2*time.Minute)); ok {
		t.Error("expired ticket accepted")
	}
	if _, ok := svc.ParseAccess(PurposeAccessTicket, ticket+"x", "app.example.com", now); ok {
		t.Error("tampered ticket accepted")
	}
	if _, ok := svc.ParseSession(ticket, now); ok {
		t.Error("ticket accepted as UI session")
	}
	other := NewService(Config{ClientID: "id", ClientSecret: "secret", Secret: "other"})
	if _, ok := other.ParseAccess(PurposeAccessTicket, ticket, "app.example.com", now); ok {
		t.Error("ticket accepted with another key")
	}
}
