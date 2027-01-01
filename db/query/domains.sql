-- name: CreateEnvironmentDomain :one
INSERT INTO environment_domains (environment_id, host, path)
VALUES ($1, $2, $3)
RETURNING id, environment_id, workspace_id, host, path, created_at;

-- name: GetEnvironmentDomain :one
SELECT id, environment_id, workspace_id, host, path, created_at
FROM environment_domains
WHERE id = $1 AND environment_id = $2;

-- name: DeleteEnvironmentDomain :exec
DELETE FROM environment_domains
WHERE id = $1 AND environment_id = $2;

-- name: ListEnvironmentDomainsForEnvironment :many
SELECT id, environment_id, workspace_id, host, path, created_at
FROM environment_domains
WHERE environment_id = $1
ORDER BY host, path;
