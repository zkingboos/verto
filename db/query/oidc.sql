-- name: CreateOIDCTrustPolicy :one
INSERT INTO oidc_trust_policies (app_id, environment_id, repository, ref_pattern, github_environment, actor)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, app_id, workspace_id, environment_id, repository, ref_pattern, github_environment, actor, revoked_at, created_at;

-- name: ListOIDCTrustPoliciesForApp :many
SELECT p.id, p.app_id, p.environment_id, p.repository, p.ref_pattern,
       p.github_environment, p.actor, p.revoked_at, p.created_at,
       e.name AS environment_name
FROM oidc_trust_policies p
LEFT JOIN environments e ON e.id = p.environment_id
WHERE p.app_id = $1
ORDER BY p.created_at DESC;

-- name: RevokeOIDCTrustPolicy :exec
UPDATE oidc_trust_policies SET revoked_at = now()
WHERE id = $1 AND app_id = $2 AND revoked_at IS NULL;

-- name: ListActiveOIDCTrustPoliciesByRepository :many
SELECT p.id, p.app_id, p.environment_id, p.repository, p.ref_pattern,
       p.github_environment, p.actor,
       a.name AS app_name, a.repo, a.image AS app_image, a.recipe_path,
       w.name AS workspace_name, w.cluster, w.base_domain
FROM oidc_trust_policies p
JOIN apps a ON a.id = p.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE lower(p.repository) = lower($1) AND p.revoked_at IS NULL
ORDER BY p.created_at ASC;
