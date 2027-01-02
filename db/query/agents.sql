-- name: UpsertAgent :one
INSERT INTO agents (cluster, agent_token_hash, version, last_seen)
VALUES ($1, $2, $3, now())
ON CONFLICT (cluster) DO UPDATE
SET agent_token_hash = EXCLUDED.agent_token_hash,
    version = EXCLUDED.version,
    last_seen = now()
RETURNING id, cluster, agent_token_hash, version, last_seen;

-- name: GetAgentByTokenHash :one
SELECT id, cluster, agent_token_hash, version, last_seen
FROM agents WHERE agent_token_hash = $1;

-- name: TouchAgent :exec
UPDATE agents SET last_seen = now() WHERE cluster = $1;

-- name: ListAgents :many
SELECT id, cluster, agent_token_hash, version, last_seen, created_at
FROM agents
ORDER BY cluster;

-- name: GetAgentByCluster :one
SELECT id, cluster, agent_token_hash, version, last_seen, created_at
FROM agents WHERE cluster = $1;

-- name: ListRegisteredClusters :many
SELECT DISTINCT cluster FROM agents ORDER BY cluster;
