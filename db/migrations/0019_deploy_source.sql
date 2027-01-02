-- +goose Up
-- Record how each deploy was authorized: 'ui' (signed-in user), 'oidc'
-- (verified GitHub Actions identity) or 'token' (static deploy token).
ALTER TABLE deploys
    ADD COLUMN source text NOT NULL DEFAULT '',
    ADD COLUMN source_repo text NOT NULL DEFAULT '',
    ADD COLUMN deploy_token_id uuid REFERENCES deploy_tokens(id) ON DELETE SET NULL;

-- Best-effort backfill of existing rows.
UPDATE deploys SET source = 'ui' WHERE actor IS NOT NULL AND run_url IS NULL AND source = '' AND EXISTS (
    SELECT 1 FROM deploy_events ev WHERE ev.deploy_id = deploys.id AND ev.stage = 'ui');
UPDATE deploys SET source = 'oidc' WHERE source = '' AND EXISTS (
    SELECT 1 FROM deploy_events ev WHERE ev.deploy_id = deploys.id AND ev.stage = 'oidc');

-- +goose Down
ALTER TABLE deploys
    DROP COLUMN IF EXISTS deploy_token_id,
    DROP COLUMN IF EXISTS source_repo,
    DROP COLUMN IF EXISTS source;
