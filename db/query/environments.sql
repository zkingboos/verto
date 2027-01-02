-- name: CreateEnvironment :one
INSERT INTO environments (app_id, name, namespace, mode, branch, image_template)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, app_id, workspace_id, name, namespace, mode, branch, image_template, created_at;

-- name: GetEnvironmentByName :one
SELECT id, app_id, workspace_id, name, namespace, mode, branch, image_template, created_at
FROM environments
WHERE app_id = $1 AND name = $2;

-- name: ListEnvironmentsForApp :many
SELECT id, app_id, workspace_id, name, namespace, mode, branch, image_template, created_at
FROM environments
WHERE app_id = $1
ORDER BY name;

-- name: UpdateEnvironmentBinding :one
UPDATE environments
SET branch = $2, image_template = $3
WHERE id = $1
RETURNING id, app_id, workspace_id, name, namespace, mode, branch, image_template, created_at;

-- name: DeleteEnvironment :exec
DELETE FROM environments WHERE id = $1;

-- name: ListEnvironmentNamespacesForCluster :many
SELECT e.namespace
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.cluster = $1
ORDER BY e.namespace;

-- Environment lookup that also carries the workspace base domain and cluster
-- (the automatic public hostname is
-- <app>-<env>-<cluster>.<base domain>).
-- name: GetEnvironmentByNameWithDomain :one
SELECT e.id, e.app_id, e.name, e.namespace, e.mode, e.branch, e.image_template, w.base_domain, w.cluster
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE e.app_id = $1 AND e.name = $2;

-- Environment lookup by bound Git branch (case-insensitive, non-empty).
-- name: GetEnvironmentByBranchWithDomain :one
SELECT e.id, e.app_id, e.name, e.namespace, e.mode, e.branch, e.image_template, w.base_domain, w.cluster
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE e.app_id = $1 AND e.branch <> '' AND lower(e.branch) = lower(sqlc.arg(branch)::text);

-- Everything needed to address an environment's objects in its cluster.
-- name: GetEnvironmentProxyContext :one
SELECT e.id AS environment_id, e.name AS env_name, e.namespace,
       a.name AS app_name, w.base_domain, w.cluster
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE e.id = $1;
