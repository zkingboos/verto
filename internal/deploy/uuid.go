package deploy

import (
	"encoding/hex"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// UUIDString converts a pgtype.UUID to hex (for JSON / logs).
func UUIDString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return hex.EncodeToString(u.Bytes[:])
}

// ParseUUID converts hex back into a pgtype.UUID.
func ParseUUID(s string) (pgtype.UUID, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid uuid %q: %w", s, err)
	}
	var u pgtype.UUID
	copy(u.Bytes[:], b)
	u.Valid = true
	return u, nil
}
