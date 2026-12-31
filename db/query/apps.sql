-- name: CreateApp :one
INSERT INTO apps (workspace_id, name, repo, recipe_path, image)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, workspace_id, name, repo, recipe_path, image, created_at;

-- name: GetAppByWorkspaceIDAndName :one
SELECT id, workspace_id, name, repo, recipe_path, image, created_at
FROM apps WHERE workspace_id = $1 AND name = $2;

-- name: ListAppsForWorkspace :many
SELECT a.id, a.workspace_id, a.name, a.repo, a.recipe_path, a.image, a.created_at
FROM apps a JOIN workspaces w ON w.id = a.workspace_id
WHERE w.name = $1
ORDER BY a.name;
