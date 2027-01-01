-- +goose Up
-- Outbound-only RPC queue: the central enqueues read-only commands for an
-- agent (health, logs, cluster snapshot, live secrets inventory); the agent
-- long-polls for them and posts the result back. No inbound cluster port.
CREATE TABLE agent_commands (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster      text NOT NULL,
    kind         text NOT NULL,
    payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
    status       text NOT NULL DEFAULT 'pending',
    result       jsonb,
    error        text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    claimed_at   timestamptz,
    completed_at timestamptz,
    CONSTRAINT agent_commands_kind_check CHECK (kind IN ('health', 'logs', 'cluster', 'secrets')),
    CONSTRAINT agent_commands_status_check CHECK (status IN ('pending', 'claimed', 'done', 'error'))
);

CREATE INDEX agent_commands_pending_idx ON agent_commands (cluster, created_at) WHERE status = 'pending';
CREATE INDEX agent_commands_latest_idx ON agent_commands (cluster, kind, completed_at DESC);

-- +goose Down
DROP TABLE agent_commands;
