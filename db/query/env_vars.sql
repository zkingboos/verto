-- name: UpsertEnvironmentVariable :one
INSERT INTO environment_variables (environment_id, key, value)
VALUES ($1, $2, $3)
ON CONFLICT (environment_id, key) DO UPDATE
SET value = EXCLUDED.value,
    updated_at = now()
RETURNING id, environment_id, workspace_id, key, value, created_at, updated_at;

-- name: DeleteEnvironmentVariable :exec
DELETE FROM environment_variables
WHERE environment_id = $1 AND key = $2;

-- Environment lookup that also carries the workspace base domain and cluster
-- (the automatic public hostname is
-- <app>-<env>-<cluster>.<base domain>).
-- name: GetEnvironmentByNameWithDomain :one
SELECT e.id, e.app_id, e.name, e.namespace, e.mode, w.base_domain, w.cluster
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE e.app_id = $1 AND e.name = $2;

-- name: ListEnvironmentVariablesForEnvironment :many
SELECT id, environment_id, workspace_id, key, value, created_at, updated_at
FROM environment_variables
WHERE environment_id = $1
ORDER BY key;
