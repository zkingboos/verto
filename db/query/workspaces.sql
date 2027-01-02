-- name: CreateWorkspace :one
INSERT INTO workspaces (name, cluster, base_domain, avatar_url, avatar_data, avatar_content_type)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, name, cluster, base_domain, avatar_url, avatar_data, avatar_content_type, created_at;

-- name: UpdateWorkspaceBaseDomain :exec
UPDATE workspaces SET base_domain = $2 WHERE id = $1;

-- name: UpdateWorkspaceAvatar :exec
UPDATE workspaces
SET avatar_url = $2, avatar_data = $3, avatar_content_type = $4
WHERE id = $1;

-- name: GetWorkspaceByName :one
SELECT id, name, cluster, base_domain, avatar_url, avatar_data, avatar_content_type, created_at
FROM workspaces WHERE name = $1;

-- name: GetWorkspaceAvatarByName :one
SELECT avatar_url, avatar_data, avatar_content_type
FROM workspaces WHERE name = $1;

-- name: ListWorkspaces :many
SELECT id, name, cluster, base_domain, avatar_url, avatar_data, avatar_content_type, created_at
FROM workspaces ORDER BY name;
