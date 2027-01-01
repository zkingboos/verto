-- name: CreateAgentCommand :one
INSERT INTO agent_commands (cluster, kind, payload)
VALUES ($1, $2, $3::jsonb)
RETURNING *;

-- name: ClaimNextAgentCommand :one
WITH next AS (
    SELECT ac.id FROM agent_commands ac
    WHERE ac.cluster = $1
      AND (ac.status = 'pending' OR (ac.status = 'claimed' AND ac.claimed_at < now() - interval '2 minutes'))
    ORDER BY ac.created_at
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE agent_commands c
SET status = 'claimed', claimed_at = now()
FROM next
WHERE c.id = next.id
RETURNING c.*;

-- name: CompleteAgentCommand :one
UPDATE agent_commands
SET status = $2,
    result = $3::jsonb,
    error = $4,
    completed_at = now()
WHERE id = $1
RETURNING *;

-- name: GetAgentCommand :one
SELECT * FROM agent_commands WHERE id = $1;

-- name: GetLatestAgentCommand :one
SELECT * FROM agent_commands
WHERE cluster = $1 AND kind = $2 AND payload->>'namespace' = $3::text
  AND status IN ('done', 'error')
ORDER BY completed_at DESC
LIMIT 1;

-- name: GetLatestAgentCommandForCluster :one
SELECT * FROM agent_commands
WHERE cluster = $1 AND kind = $2 AND status IN ('done', 'error')
ORDER BY completed_at DESC
LIMIT 1;
