-- name: CreateManagedResource :one
INSERT INTO managed_resources (
    environment_id, kind, name, access_key_id, secret, ref,
    provider_id, provider_scope, provider_name, redis_isolation, redis_server
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE(NULLIF($10::text, ''), 'prefix'), $11)
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at;

-- name: UpdateManagedResourceCredentials :one
UPDATE managed_resources
SET access_key_id = $2, secret = $3
WHERE id = $1
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at;

-- name: ListManagedResourcesForEnvironment :many
SELECT id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at
FROM managed_resources
WHERE environment_id = $1
ORDER BY kind;

-- name: DeleteManagedResource :exec
DELETE FROM managed_resources WHERE id = $1;

-- name: ListManagedResourcesForWorkspace :many
SELECT mr.id, mr.environment_id, mr.kind, mr.name, mr.access_key_id, mr.secret, mr.ref,
       mr.provider_id, mr.provider_scope, mr.provider_name, mr.created_at,
       a.name AS app_name, e.name AS env_name
FROM managed_resources mr
JOIN environments e ON e.id = mr.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.name = $1
ORDER BY a.name, e.name, mr.kind;

-- name: ListRedisManagedResourcesForReconcile :many
SELECT mr.id, mr.environment_id, mr.kind, mr.name, mr.access_key_id, mr.secret, mr.ref,
       mr.provider_id, mr.provider_scope, mr.provider_name, mr.redis_isolation, mr.redis_db, mr.redis_server, mr.created_at,
       w.name AS workspace_name, w.cluster AS cluster, a.name AS app_name, e.name AS env_name
FROM managed_resources mr
JOIN environments e ON e.id = mr.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE mr.kind = 'redis'
ORDER BY w.name, a.name, e.name;

-- Other environments whose Redis user has the same name on the same server
-- (provider_id NULL = the central admin Redis; an in-cluster provider is one
-- server per cluster; redis_server also catches two registrations of the same
-- physical server). Sanitizing and truncating workspace/app/environment names
-- can map two environments to one ACL user.
-- name: CountOtherRedisResourcesWithName :one
SELECT count(*) FROM managed_resources mr
JOIN environments e ON e.id = mr.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE mr.kind = 'redis'
  AND mr.name = sqlc.arg(name)
  AND mr.environment_id <> sqlc.arg(environment_id)
  AND (
      (sqlc.arg(redis_server)::text <> '' AND mr.redis_server = sqlc.arg(redis_server)::text)
      OR (
          mr.provider_id IS NOT DISTINCT FROM sqlc.narg(provider_id)::uuid
          AND (mr.provider_scope <> 'in_cluster' OR w.cluster = sqlc.arg(cluster)::text)
      )
  );

-- Picks the lowest free logical database on the same server (1..max-1;
-- database 0 stays with prefix-mode environments), skipping indexes the caller
-- found non-empty. A NULL redis_db in the result means none is free. The
-- unique index (redis_server, redis_db) makes concurrent allocations fail
-- rather than share an index.
-- name: AllocateManagedResourceRedisDB :one
UPDATE managed_resources
SET redis_isolation = 'database',
    redis_server = sqlc.arg(redis_server),
    redis_db = (
        SELECT g FROM generate_series(1, GREATEST(sqlc.arg(max_databases)::int, 1) - 1) AS g
        WHERE NOT EXISTS (
            SELECT 1 FROM managed_resources o
            WHERE o.redis_server = sqlc.arg(redis_server) AND o.redis_db = g
        )
        AND g <> ALL(sqlc.arg(excluded)::int[])
        ORDER BY g
        LIMIT 1
    )
WHERE managed_resources.id = sqlc.arg(id)
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at;

-- Frees the environment's logical database and returns it to prefix mode
-- (the caller flushes the database first so the index can be reused clean).
-- redis_server is kept so collision checks continue to know which server the
-- prefix user lives on.
-- name: ReleaseManagedResourceRedisDB :one
UPDATE managed_resources
SET redis_isolation = 'prefix', redis_db = NULL
WHERE id = $1
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at;

-- name: UpdateManagedResourceRef :one
UPDATE managed_resources
SET ref = $2
WHERE id = $1
RETURNING id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at;

-- name: GetManagedResource :one
SELECT id, environment_id, workspace_id, kind, name, access_key_id, secret, ref, provider_id, provider_scope, provider_name, redis_isolation, redis_db, redis_server, created_at
FROM managed_resources
WHERE id = $1;

-- name: CountRedisDatabaseResourcesOnServer :one
SELECT count(*) FROM managed_resources
WHERE kind = 'redis' AND redis_isolation = 'database' AND redis_server = $1;

-- name: CountOtherRedisDatabaseResourcesOnServer :one
SELECT count(*) FROM managed_resources
WHERE kind = 'redis' AND redis_isolation = 'database' AND redis_server = sqlc.arg(redis_server) AND id <> sqlc.arg(exclude_id) AND redis_db IS NOT NULL;
