-- name: CreateServiceProvider :one
INSERT INTO service_providers (
    name, kind, scope, cluster_name, target_mode, target_clusters,
    endpoint, secret_ref, credentials_json, config_json, enabled
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11)
RETURNING *;

-- name: GetServiceProvider :one
SELECT * FROM service_providers WHERE id = $1;

-- name: GetServiceProviderByName :one
SELECT * FROM service_providers WHERE name = $1;

-- name: ListServiceProviders :many
SELECT * FROM service_providers
ORDER BY kind, scope DESC, name;

-- name: ListEnabledServiceProviders :many
SELECT * FROM service_providers
WHERE enabled = true
ORDER BY kind, scope DESC, name;

-- name: ListServiceProvidersByKind :many
SELECT * FROM service_providers
WHERE kind = $1
ORDER BY scope DESC, name;

-- name: ListEnabledServiceProvidersByKind :many
SELECT * FROM service_providers
WHERE kind = $1 AND enabled = true
ORDER BY scope DESC, name;

-- name: UpdateServiceProvider :one
UPDATE service_providers
SET name = $2,
    kind = $3,
    scope = $4,
    cluster_name = $5,
    target_mode = $6,
    target_clusters = $7,
    endpoint = $8,
    secret_ref = $9,
    credentials_json = $10::jsonb,
    config_json = $11::jsonb,
    enabled = $12,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: SetServiceProviderEnabled :one
UPDATE service_providers
SET enabled = $2, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteServiceProvider :exec
DELETE FROM service_providers WHERE id = $1;
