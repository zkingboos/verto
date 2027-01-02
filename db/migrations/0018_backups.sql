-- +goose Up
-- Scheduled S3 logical backups of the control plane (no WAL, no pg_dump).
--
-- Both tables describe THIS instance, not the control-plane state, so they are
-- deliberately left out of the backup archives: a restore keeps the local
-- target, schedule and history, and a restored copy never starts writing to
-- (or pruning) the original instance's bucket.
CREATE TABLE backup_config (
    singleton             boolean PRIMARY KEY DEFAULT true,
    enabled               boolean NOT NULL DEFAULT false,
    interval_hours        integer NOT NULL DEFAULT 24,
    retention_count       integer NOT NULL DEFAULT 7,
    -- provider_id set = use that s3 service provider's endpoint and keys;
    -- NULL = use the dedicated s3_* settings below.
    provider_id           uuid REFERENCES service_providers(id) ON DELETE SET NULL,
    s3_endpoint           text NOT NULL DEFAULT '',
    s3_region             text NOT NULL DEFAULT '',
    s3_bucket             text NOT NULL DEFAULT '',
    s3_prefix             text NOT NULL DEFAULT '',
    s3_access_key         text NOT NULL DEFAULT '',
    s3_secret_key         text NOT NULL DEFAULT '',
    encryption_enabled    boolean NOT NULL DEFAULT false,
    encryption_passphrase text NOT NULL DEFAULT '',
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT backup_config_singleton_check CHECK (singleton),
    CONSTRAINT backup_config_interval_check CHECK (interval_hours BETWEEN 1 AND 8760),
    CONSTRAINT backup_config_retention_check CHECK (retention_count BETWEEN 1 AND 1000),
    CONSTRAINT backup_config_encryption_check CHECK (NOT encryption_enabled OR encryption_passphrase <> '')
);

CREATE TABLE backup_runs (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    trigger       text NOT NULL,
    status        text NOT NULL DEFAULT 'running',
    -- where the object was written: pruning and downloads only ever touch
    -- objects that live in the currently configured target.
    s3_endpoint   text NOT NULL DEFAULT '',
    s3_bucket     text NOT NULL DEFAULT '',
    s3_key        text NOT NULL DEFAULT '',
    size_bytes    bigint NOT NULL DEFAULT 0,
    sha256        text NOT NULL DEFAULT '',
    encrypted     boolean NOT NULL DEFAULT false,
    -- Deduplication: hash of the plaintext rows without volatile columns, and
    -- the backup_config.updated_at the run used. A scheduled run that matches
    -- the newest stored backup on both is recorded as 'skipped' and points to it.
    content_sha256    text NOT NULL DEFAULT '',
    config_updated_at timestamptz,
    duplicate_of      uuid REFERENCES backup_runs(id) ON DELETE SET NULL,
    error_message text NOT NULL DEFAULT '',
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    pruned_at     timestamptz,
    CONSTRAINT backup_runs_trigger_check CHECK (trigger IN ('scheduled', 'manual')),
    CONSTRAINT backup_runs_status_check CHECK (status IN ('running', 'succeeded', 'failed', 'skipped'))
);

CREATE INDEX backup_runs_started_idx ON backup_runs (started_at DESC);

-- Central-only tables (S3 keys, passphrase): RLS with no policy fails closed
-- for the restricted verto_tenant role.
ALTER TABLE backup_config ENABLE ROW LEVEL SECURITY;
ALTER TABLE backup_runs ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS backup_runs;
DROP TABLE IF EXISTS backup_config;
