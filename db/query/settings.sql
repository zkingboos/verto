-- Central-wide integration settings (interactive UI configuration). Keys are
-- logical names (cf_account_id, cf_api_token, glitchtip_url, vm_url, ...).

-- name: GetSetting :one
SELECT value FROM central_settings WHERE key = $1;

-- name: UpsertSetting :exec
INSERT INTO central_settings (key, value)
VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();

-- name: DeleteSetting :exec
DELETE FROM central_settings WHERE key = $1;

-- name: ListSettings :many
SELECT key, value, updated_at FROM central_settings ORDER BY key;

-- name: ListSettingsByKeys :many
SELECT key, value FROM central_settings WHERE key = ANY(sqlc.arg(keys)::text[]);

-- name: InsertSettingIfAbsent :exec
INSERT INTO central_settings (key, value)
VALUES ($1, $2)
ON CONFLICT (key) DO NOTHING;
