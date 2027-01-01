-- name: CreateManagedResource :one
INSERT INTO managed_resources (environment_id, kind, name, access_key_id, secret, ref)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, environment_id, kind, name, access_key_id, secret, ref, created_at;

-- name: UpdateManagedResourceCredentials :one
UPDATE managed_resources
SET access_key_id = $2, secret = $3
WHERE id = $1
RETURNING id, environment_id, kind, name, access_key_id, secret, ref, created_at;

-- name: ListManagedResourcesForEnvironment :many
SELECT id, environment_id, kind, name, access_key_id, secret, ref, created_at
FROM managed_resources
WHERE environment_id = $1
ORDER BY kind;

-- name: DeleteManagedResource :exec
DELETE FROM managed_resources WHERE id = $1;
