-- Scheduled control-plane backups: configuration, run history, replica lock and
-- the helpers a restore needs besides the raw table load.

-- name: GetBackupConfig :one
SELECT * FROM backup_config WHERE singleton;

-- name: UpsertBackupConfig :exec
INSERT INTO backup_config (
    enabled, interval_hours, retention_count, provider_id,
    s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key, s3_secret_key,
    encryption_enabled, encryption_passphrase
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (singleton) DO UPDATE
SET enabled = EXCLUDED.enabled,
    interval_hours = EXCLUDED.interval_hours,
    retention_count = EXCLUDED.retention_count,
    provider_id = EXCLUDED.provider_id,
    s3_endpoint = EXCLUDED.s3_endpoint,
    s3_region = EXCLUDED.s3_region,
    s3_bucket = EXCLUDED.s3_bucket,
    s3_prefix = EXCLUDED.s3_prefix,
    s3_access_key = EXCLUDED.s3_access_key,
    s3_secret_key = EXCLUDED.s3_secret_key,
    encryption_enabled = EXCLUDED.encryption_enabled,
    encryption_passphrase = EXCLUDED.encryption_passphrase,
    updated_at = now();

-- name: RelinkBackupProvider :exec
-- Replacing service_providers during a restore nulls backup_config.provider_id
-- (ON DELETE SET NULL); point it back when the provider exists in the archive.
UPDATE backup_config
SET provider_id = sqlc.arg(provider_id)::uuid
WHERE EXISTS (SELECT 1 FROM service_providers p WHERE p.id = sqlc.arg(provider_id)::uuid);

-- name: CreateBackupRun :one
INSERT INTO backup_runs (trigger, s3_endpoint, s3_bucket, s3_key, encrypted, config_updated_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: FinishBackupRun :exec
UPDATE backup_runs
SET status = $2, size_bytes = $3, sha256 = $4, error_message = $5, content_sha256 = $6, finished_at = now()
WHERE id = $1;

-- name: SkipBackupRun :exec
-- The content is already stored by duplicate_of; no object was written.
UPDATE backup_runs
SET status = 'skipped', s3_key = '', content_sha256 = $2, duplicate_of = $3, finished_at = now()
WHERE id = $1;

-- name: GetLatestStoredBackupRun :one
-- The newest backup that still exists in the target.
SELECT * FROM backup_runs
WHERE status = 'succeeded' AND pruned_at IS NULL
  AND s3_endpoint = sqlc.arg(s3_endpoint) AND s3_bucket = sqlc.arg(s3_bucket)
ORDER BY started_at DESC
LIMIT 1;

-- name: FailInterruptedBackupRuns :exec
-- Only called while holding the backup lock: nothing else can be running, so a
-- leftover 'running' row belongs to a process that died.
UPDATE backup_runs
SET status = 'failed', error_message = 'interrupted before finishing', finished_at = now()
WHERE status = 'running';

-- name: GetBackupRun :one
SELECT * FROM backup_runs WHERE id = $1;

-- name: ListBackupRuns :many
-- The newest rows plus every stored backup, so a long streak of skipped runs
-- never hides the backup that can be restored.
SELECT * FROM backup_runs
WHERE (status = 'succeeded' AND pruned_at IS NULL)
   OR id IN (SELECT r.id FROM backup_runs r ORDER BY r.started_at DESC LIMIT $1)
ORDER BY started_at DESC;

-- name: GetScheduledBackupDue :one
-- Due when no scheduled run exists, the last one is older than the interval,
-- or the last one failed and the retry delay has passed. Uses the database
-- clock so replicas with skewed clocks agree.
SELECT NOT EXISTS (
    SELECT 1 FROM (
        SELECT status, started_at FROM backup_runs
        WHERE trigger = 'scheduled'
        ORDER BY started_at DESC
        LIMIT 1
    ) last
    WHERE last.started_at > now() - CASE
        WHEN last.status = 'failed' THEN
            LEAST(make_interval(hours => sqlc.arg(interval_hours)::int), make_interval(mins => sqlc.arg(retry_minutes)::int))
        ELSE make_interval(hours => sqlc.arg(interval_hours)::int)
    END
) AS due;

-- name: ListPrunableBackupRuns :many
-- Successful, not yet pruned runs of the current target beyond the newest N.
-- Skipped runs hold no object and do not count, so an unchanged instance never
-- ages out its only copy; the newest backup is kept whatever N is.
SELECT * FROM backup_runs
WHERE status = 'succeeded' AND pruned_at IS NULL
  AND s3_endpoint = sqlc.arg(s3_endpoint) AND s3_bucket = sqlc.arg(s3_bucket)
ORDER BY started_at DESC
OFFSET GREATEST(sqlc.arg(keep)::int, 1);

-- name: MarkBackupRunPruned :exec
UPDATE backup_runs SET pruned_at = now() WHERE id = $1;

-- name: DeleteOldBackupRuns :exec
-- Keep the history table bounded: rows without a stored object expire.
DELETE FROM backup_runs
WHERE (status IN ('failed', 'skipped') OR pruned_at IS NOT NULL)
  AND started_at < now() - interval '90 days';

-- name: TryBackupLock :one
-- Session-level advisory lock shared by every central replica.
SELECT pg_try_advisory_lock(sqlc.arg(key)::bigint) AS locked;

-- name: ReleaseBackupLock :one
SELECT pg_advisory_unlock(sqlc.arg(key)::bigint) AS released;

-- name: TryRestoreLock :one
-- Same key space as TryBackupLock, released when the restore tx ends.
SELECT pg_try_advisory_xact_lock(sqlc.arg(key)::bigint) AS locked;

-- name: IsInstanceInitialized :one
-- First-access restore is only possible while this is false.
SELECT (
    EXISTS (SELECT 1 FROM users)
    OR EXISTS (SELECT 1 FROM workspaces)
    OR EXISTS (SELECT 1 FROM agents)
)::boolean AS initialized;

-- name: HasActiveSuperAdmin :one
-- A restore must leave someone who can administer the instance.
SELECT EXISTS (SELECT 1 FROM users WHERE is_super_admin AND status = 'active')::boolean AS has_admin;

-- name: FailUnfinishedDeploys :exec
-- A restored queue must not replay deploys that were in flight when the backup
-- was taken.
UPDATE deploys SET state = 'failed', updated_at = now()
WHERE state IN ('pending', 'claimed', 'running');
