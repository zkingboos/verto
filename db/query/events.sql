-- name: AddDeployEvent :exec
INSERT INTO deploy_events (deploy_id, stage, detail) VALUES ($1, $2, $3);

-- name: ListDeployEvents :many
SELECT id, deploy_id, workspace_id, stage, detail, created_at
FROM deploy_events WHERE deploy_id = $1 ORDER BY created_at;

-- Recent deploy events across all apps/environments of a workspace (tenant Health view).
-- name: ListDeployEventsForWorkspace :many
SELECT ev.id, ev.deploy_id, ev.stage, ev.detail, ev.created_at,
       d.sha, a.name AS app_name, e.name AS env_name
FROM deploy_events ev
JOIN deploys d ON d.id = ev.deploy_id
JOIN environments e ON e.id = d.environment_id
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
WHERE w.name = $1
ORDER BY ev.created_at DESC
LIMIT $2;
