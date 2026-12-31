package deploy

import (
	"encoding/hex"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// UUIDString converte um pgtype.UUID em hex (para JSON / logs).
func UUIDString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return hex.EncodeToString(u.Bytes[:])
}

// ParseUUID reconverte um hex em pgtype.UUID.
func ParseUUID(s string) (pgtype.UUID, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("uuid inválido %q: %w", s, err)
	}
	var u pgtype.UUID
	copy(u.Bytes[:], b)
	u.Valid = true
	return u, nil
}
