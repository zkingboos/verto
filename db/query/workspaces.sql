-- name: CreateWorkspace :one
INSERT INTO workspaces (name, cluster, base_domain)
VALUES ($1, $2, $3)
RETURNING id, name, cluster, base_domain, created_at;

-- name: UpdateWorkspaceBaseDomain :exec
UPDATE workspaces SET base_domain = $2 WHERE id = $1;

-- name: GetWorkspaceByName :one
SELECT id, name, cluster, base_domain, created_at
FROM workspaces WHERE name = $1;

-- name: ListWorkspaces :many
SELECT id, name, cluster, base_domain, created_at
FROM workspaces ORDER BY name;
