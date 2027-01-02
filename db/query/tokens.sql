-- name: CreateDeployToken :one
INSERT INTO deploy_tokens (app_id, token_hash, environment_id)
VALUES ($1, $2, $3)
RETURNING id, app_id, workspace_id, token_hash, environment_id, created_at;

-- Tokens listed for the app page (never the plain value — only the hash).
-- name: ListDeployTokensForApp :many
SELECT t.id, t.app_id, t.token_hash, t.environment_id, t.revoked_at, t.created_at,
       e.name AS environment_name
FROM deploy_tokens t
LEFT JOIN environments e ON e.id = t.environment_id
WHERE t.app_id = $1
ORDER BY t.created_at DESC;

-- name: RevokeDeployToken :exec
UPDATE deploy_tokens SET revoked_at = now()
WHERE id = $1 AND app_id = $2 AND revoked_at IS NULL;

-- name: GetDeployTokenByHash :one
SELECT t.id, t.app_id, t.token_hash, t.environment_id, t.revoked_at,
       a.name AS app_name, a.repo, a.image AS app_image, a.recipe_path,
       w.name AS workspace_name, w.cluster, w.base_domain
FROM deploy_tokens t
JOIN apps a ON a.id = t.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE t.token_hash = $1 AND t.revoked_at IS NULL;
