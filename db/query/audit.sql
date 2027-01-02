-- Append-only audit trail of mutating requests.

-- name: CreateAuditLog :exec
INSERT INTO audit_logs (actor_type, actor_id, actor_name, method, path, action,
    resource_type, resource_id, status_code, ip, user_agent, metadata_json)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- Empty/zero filters match everything; text filters are substring matches.
-- name: ListAuditLogs :many
SELECT id, actor_type, actor_id, actor_name, method, path, action, resource_type,
       resource_id, status_code, ip, user_agent, metadata_json, created_at
FROM audit_logs
WHERE (sqlc.arg(actor)::text = '' OR strpos(lower(actor_name), lower(sqlc.arg(actor)::text)) > 0 OR actor_type = sqlc.arg(actor)::text)
  AND (sqlc.arg(method)::text = '' OR method = sqlc.arg(method)::text)
  AND (sqlc.arg(search)::text = '' OR strpos(lower(path), lower(sqlc.arg(search)::text)) > 0
       OR strpos(lower(action), lower(sqlc.arg(search)::text)) > 0)
  AND status_code BETWEEN sqlc.arg(status_min)::int AND sqlc.arg(status_max)::int
ORDER BY id DESC
LIMIT sqlc.arg(page_limit)::int OFFSET sqlc.arg(page_offset)::int;

-- name: CountAuditLogs :one
SELECT count(*)
FROM audit_logs
WHERE (sqlc.arg(actor)::text = '' OR strpos(lower(actor_name), lower(sqlc.arg(actor)::text)) > 0 OR actor_type = sqlc.arg(actor)::text)
  AND (sqlc.arg(method)::text = '' OR method = sqlc.arg(method)::text)
  AND (sqlc.arg(search)::text = '' OR strpos(lower(path), lower(sqlc.arg(search)::text)) > 0
       OR strpos(lower(action), lower(sqlc.arg(search)::text)) > 0)
  AND status_code BETWEEN sqlc.arg(status_min)::int AND sqlc.arg(status_max)::int;
