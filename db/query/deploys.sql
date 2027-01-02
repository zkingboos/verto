-- name: CreateDeploy :one
INSERT INTO deploys (app_id, environment_id, sha, image, run_url, actor, source, source_repo, deploy_token_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, app_id, environment_id, workspace_id, sha, image, state, created_at;

-- A new POST supersedes previous pending jobs for the same environment (FIFO, newest wins).
-- name: SupersedePendingForEnvironment :exec
UPDATE deploys SET state = 'superseded', updated_at = now()
WHERE environment_id = $1 AND state = 'pending';

-- The agent claims the next pending job for ITS cluster, with SKIP LOCKED (safe active-active).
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
SELECT id, app_id, environment_id, workspace_id, sha, image, state, run_url, actor, created_at, updated_at
FROM deploys WHERE id = $1;

-- name: ListDeploysForEnvironment :many
SELECT id, app_id, environment_id, workspace_id, sha, image, state, run_url, actor,
       source, source_repo, deploy_token_id, created_at, updated_at
FROM deploys WHERE environment_id = $1
ORDER BY created_at DESC LIMIT $2;

-- Full deploy row with app/environment/workspace names, for the UI detail page.
-- name: GetDeployDetail :one
SELECT d.id, d.sha, d.image, d.state, d.run_url, d.actor, d.source, d.source_repo, d.deploy_token_id, d.created_at, d.updated_at,
       a.name AS app_name, e.name AS env_name, e.namespace, w.name AS workspace_name, w.base_domain, w.cluster
FROM deploys d
JOIN environments e ON e.id = d.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE d.id = $1;

-- Recent deploys across all apps/environments of a workspace (tenant Health view).
-- name: ListDeploysForWorkspace :many
SELECT d.id, d.sha, d.image, d.state, d.actor, d.created_at,
       a.name AS app_name, e.name AS env_name
FROM deploys d
JOIN environments e ON e.id = d.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.name = $1
ORDER BY d.created_at DESC
LIMIT $2;

-- A deploy that is queued or has been handed to the agent and has not finished:
-- while enforcing access the agent could claim a pending deploy and receive
-- unprotected manifests before the new policy is saved.
-- name: CountInFlightDeploysForEnvironment :one
SELECT count(*) FROM deploys
WHERE environment_id = $1 AND state IN ('pending', 'claimed', 'running');
