-- name: CreateManagedResource :one
INSERT INTO managed_resources (environment_id, kind, name, password, ref)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, environment_id, kind, name, password, ref, created_at;

-- name: ListManagedResourcesForEnvironment :many
SELECT id, environment_id, kind, name, password, ref, created_at
FROM managed_resources
WHERE environment_id = $1
ORDER BY kind;

-- name: DeleteManagedResource :exec
DELETE FROM managed_resources WHERE id = $1;
