-- name: CreateEnvironment :one
INSERT INTO environments (app_id, name, namespace, mode)
VALUES ($1, $2, $3, $4)
RETURNING id, app_id, workspace_id, name, namespace, mode, created_at;

-- name: GetEnvironmentByName :one
SELECT id, app_id, workspace_id, name, namespace, mode, created_at
FROM environments
WHERE app_id = $1 AND name = $2;

-- name: ListEnvironmentsForApp :many
SELECT id, app_id, workspace_id, name, namespace, mode, created_at
FROM environments
WHERE app_id = $1
ORDER BY name;

-- name: DeleteEnvironment :exec
DELETE FROM environments WHERE id = $1;

-- name: ListEnvironmentNamespacesForCluster :many
SELECT e.namespace
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.cluster = $1
ORDER BY e.namespace;
