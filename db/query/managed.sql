-- name: CreateManagedResource :one
INSERT INTO managed_resources (
    environment_id, kind, name, access_key_id, secret, ref,
    provider_id, provider_scope, provider_name
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, created_at;

-- name: UpdateManagedResourceCredentials :one
UPDATE managed_resources
SET access_key_id = $2, secret = $3
WHERE id = $1
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, created_at;

-- name: ListManagedResourcesForEnvironment :many
SELECT id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, created_at
FROM managed_resources
WHERE environment_id = $1
ORDER BY kind;

-- name: DeleteManagedResource :exec
DELETE FROM managed_resources WHERE id = $1;

-- name: ListManagedResourcesForWorkspace :many
SELECT mr.id, mr.environment_id, mr.kind, mr.name, mr.access_key_id, mr.secret, mr.ref,
       mr.provider_id, mr.provider_scope, mr.provider_name, mr.created_at,
       a.name AS app_name, e.name AS env_name
FROM managed_resources mr
JOIN environments e ON e.id = mr.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.name = $1
ORDER BY a.name, e.name, mr.kind;

-- name: ListRedisManagedResourcesForReconcile :many
SELECT mr.id, mr.environment_id, mr.kind, mr.name, mr.access_key_id, mr.secret, mr.ref,
       mr.provider_id, mr.provider_scope, mr.provider_name, mr.created_at,
       w.name AS workspace_name, w.cluster AS cluster, a.name AS app_name, e.name AS env_name
FROM managed_resources mr
JOIN environments e ON e.id = mr.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE mr.kind = 'redis'
ORDER BY w.name, a.name, e.name;
