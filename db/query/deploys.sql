-- name: CreateDeploy :one
INSERT INTO deploys (app_id, environment_id, sha, image, run_url, actor)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, app_id, environment_id, sha, image, state, created_at;

-- Um POST novo supersede os pendentes anteriores do mesmo ambiente (FIFO, o mais novo vence).
-- name: SupersedePendingForEnvironment :exec
UPDATE deploys SET state = 'superseded', updated_at = now()
WHERE environment_id = $1 AND state = 'pending';

-- O agent reclama o próximo job pendente do SEU cluster, com SKIP LOCKED (active-active seguro).
-- name: ClaimNextDeployForCluster :one
WITH candidate AS (
    SELECT d.id
    FROM deploys d
    JOIN environments e ON e.id = d.environment_id
    JOIN apps a ON a.id = e.app_id
    JOIN workspaces w ON w.id = a.workspace_id
    WHERE d.state = 'pending' AND w.cluster = $1
    ORDER BY d.created_at
    FOR UPDATE OF d SKIP LOCKED
    LIMIT 1
),
claimed AS (
    UPDATE deploys d
    SET state = 'claimed', updated_at = now()
    FROM candidate c
    WHERE d.id = c.id
    RETURNING d.id, d.app_id, d.environment_id, d.sha, d.image, d.state, d.created_at
)
SELECT
    cl.id, cl.app_id, cl.environment_id, cl.sha, cl.image, cl.state, cl.created_at,
    a.name AS app_name, a.repo, a.recipe_path, a.image AS app_image,
    e.name AS env_name, e.namespace, e.mode,
    w.name AS workspace_name, w.cluster, w.base_domain
FROM claimed cl
JOIN environments e ON e.id = cl.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id;

-- name: UpdateDeployState :exec
UPDATE deploys SET state = $2, updated_at = now() WHERE id = $1;

-- name: GetDeploy :one
SELECT id, app_id, environment_id, sha, image, state, run_url, actor, created_at, updated_at
FROM deploys WHERE id = $1;

-- name: ListDeploysForEnvironment :many
SELECT id, app_id, environment_id, sha, image, state, run_url, actor, created_at, updated_at
FROM deploys WHERE environment_id = $1
ORDER BY created_at DESC LIMIT $2;
