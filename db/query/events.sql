-- name: AddDeployEvent :exec
INSERT INTO deploy_events (deploy_id, stage, detail) VALUES ($1, $2, $3);

-- name: ListDeployEvents :many
SELECT id, deploy_id, stage, detail, created_at
FROM deploy_events WHERE deploy_id = $1 ORDER BY created_at;
