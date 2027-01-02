-- name: GetNamespaceOwner :one
SELECT o.cluster, o.namespace, o.workspace_id, w.name AS workspace_name, o.created_at
FROM namespace_owners o
JOIN workspaces w ON w.id = o.workspace_id
WHERE o.cluster = sqlc.arg(cluster)::text AND o.namespace = lower(btrim(sqlc.arg(namespace)::text));

-- Non-leaking check usable by RLS-scoped verto_tenant connections.
-- name: IsNamespaceAvailable :one
SELECT verto_namespace_available(
    sqlc.arg(cluster)::text,
    sqlc.arg(namespace)::text,
    sqlc.arg(workspace_id)::uuid
)::bool AS available;

-- First workspace to use a namespace owns it; a no-op when already owned.
-- name: ClaimNamespace :exec
INSERT INTO namespace_owners (cluster, namespace, workspace_id)
VALUES (sqlc.arg(cluster)::text, lower(btrim(sqlc.arg(namespace)::text)), sqlc.arg(workspace_id)::uuid)
ON CONFLICT (cluster, namespace) DO NOTHING;

-- Backfill namespace ownership after restoring a pre-0022 backup archive.
-- name: BackfillNamespaceOwners :exec
INSERT INTO namespace_owners (cluster, namespace, workspace_id, created_at)
SELECT DISTINCT ON (w.cluster, lower(btrim(e.namespace))) w.cluster, lower(btrim(e.namespace)), e.workspace_id, e.created_at
FROM environments e
JOIN workspaces w ON w.id = e.workspace_id
ORDER BY w.cluster, lower(btrim(e.namespace)), e.created_at, e.id
ON CONFLICT (cluster, namespace) DO NOTHING;

-- Environments that use a namespace owned by a different workspace
-- (pre-existing conflicts from before ownership was enforced).
-- name: ListNamespaceConflicts :many
SELECT e.id AS environment_id, e.name AS environment_name, a.name AS app_name,
       e.workspace_id, w.name AS workspace_name, w.cluster, e.namespace,
       o.workspace_id AS owner_workspace_id, ow.name AS owner_workspace_name, e.created_at
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = e.workspace_id
JOIN namespace_owners o ON o.cluster = w.cluster AND o.namespace = lower(btrim(e.namespace))
JOIN workspaces ow ON ow.id = o.workspace_id
WHERE o.workspace_id <> e.workspace_id
ORDER BY w.cluster, lower(btrim(e.namespace)), e.created_at;

-- Ownership of the namespace an environment deploys into (zero rows when
-- the namespace is unowned).
-- name: GetEnvironmentNamespaceOwner :one
SELECT e.workspace_id AS env_workspace_id, o.workspace_id AS owner_workspace_id,
       ow.name AS owner_workspace_name, lower(btrim(e.namespace))::text AS namespace, w.cluster
FROM environments e
JOIN workspaces w ON w.id = e.workspace_id
LEFT JOIN namespace_owners o ON o.cluster = w.cluster AND o.namespace = lower(btrim(e.namespace))
LEFT JOIN workspaces ow ON ow.id = o.workspace_id
WHERE e.id = $1;
