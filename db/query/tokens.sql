-- name: CreateDeployToken :one
INSERT INTO deploy_tokens (app_id, token_hash, environment_id)
VALUES ($1, $2, $3)
RETURNING id, app_id, token_hash, environment_id, created_at;

-- name: GetDeployTokenByHash :one
SELECT t.id, t.app_id, t.token_hash, t.environment_id, t.revoked_at,
       a.name AS app_name, a.repo, a.image AS app_image, a.recipe_path,
       w.name AS workspace_name, w.cluster, w.base_domain
FROM deploy_tokens t
JOIN apps a ON a.id = t.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE t.token_hash = $1 AND t.revoked_at IS NULL;
