package provision

import (
	"context"
	"testing"
)

func TestSQLAndRedisInjectionRejected(t *testing.T) {
	badPGNames := []string{
		"",
		`acme"; DROP DATABASE verto; --`,
		`acme' OR '1'='1`,
		"UPPERCASE",
		"1starts_with_digit",
		"has-hyphen",
		"has space",
		"has\nnewline",
	}
	for _, bad := range badPGNames {
		if err := ValidatePostgresIdentifier(bad); err == nil {
			t.Errorf("ValidatePostgresIdentifier(%q) = nil, want error", bad)
		}
		if err := EnsurePostgresDirect(context.Background(), "postgres://unused", bad, "validpass"); err == nil {
			t.Errorf("EnsurePostgresDirect(%q) = nil, want error", bad)
		}
		if err := DropPostgresDirect(context.Background(), "postgres://unused", bad); err == nil {
			t.Errorf("DropPostgresDirect(%q) = nil, want error", bad)
		}
	}
	if err := EnsurePostgresDirect(context.Background(), "postgres://unused", "valid_db_1", "bad\x00pass"); err == nil {
		t.Error("expected error for NUL byte in postgres password")
	}
	if err := EnsurePostgresDirect(context.Background(), "postgres://unused", "valid_db_1", "bad\npass"); err == nil {
		t.Error("expected error for newline in postgres password")
	}

	badRedisNames := []string{
		"",
		"user +@all ~*",
		"-@all",
		"+@admin",
		"~*",
		"@dangerous",
		"user\r\nFLUSHALL",
		"user name",
	}
	for _, bad := range badRedisNames {
		if err := ValidateRedisACLName(bad); err == nil {
			t.Errorf("ValidateRedisACLName(%q) = nil, want error", bad)
		}
		if err := EnsureRedisDirect(context.Background(), "127.0.0.1:1", bad, "validpass", "valid:"); err == nil {
			t.Errorf("EnsureRedisDirect(%q) = nil, want error", bad)
		}
		if err := DropRedisDirect(context.Background(), "127.0.0.1:1", bad); err == nil {
			t.Errorf("DropRedisDirect(%q) = nil, want error", bad)
		}
	}
	if err := EnsureRedisDirect(context.Background(), "127.0.0.1:1", "valid_user", "pass with space", "valid:"); err == nil {
		t.Error("expected error for whitespace in redis password")
	}
	if err := EnsureRedisDirect(context.Background(), "127.0.0.1:1", "valid_user", "validpass", "~* +@all"); err == nil {
		t.Error("expected error for ACL injection in redis key prefix")
	}
}
