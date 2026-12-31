-- +goose Up
-- Verto — schema inicial (espelho de db/schema.sql; sqlc lê o schema.sql).

CREATE TABLE workspaces (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL UNIQUE,
    cluster     text NOT NULL,
    base_domain text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE apps (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         text NOT NULL,
    repo         text NOT NULL,
    recipe_path  text NOT NULL DEFAULT 'deploy.yaml',
    image        text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name)
);

CREATE TABLE environments (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id     uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    name       text NOT NULL,
    namespace  text NOT NULL,
    mode       text NOT NULL DEFAULT 'auto',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (app_id, name),
    CONSTRAINT environments_mode_check CHECK (mode IN ('auto', 'manual'))
);

CREATE TABLE deploy_tokens (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id         uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    token_hash     text NOT NULL UNIQUE,
    environment_id uuid REFERENCES environments(id) ON DELETE CASCADE,
    revoked_at     timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agents (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster          text NOT NULL UNIQUE,
    agent_token_hash text NOT NULL UNIQUE,
    version          text,
    last_seen        timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE deploys (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id         uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sha            text NOT NULL,
    image          text NOT NULL,
    state          text NOT NULL DEFAULT 'pending',
    run_url        text,
    actor          text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT deploys_state_check CHECK (state IN ('pending','claimed','running','done','failed','superseded'))
);

CREATE INDEX deploys_pending_idx ON deploys (created_at) WHERE state = 'pending';

CREATE TABLE deploy_events (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    deploy_id  uuid NOT NULL REFERENCES deploys(id) ON DELETE CASCADE,
    stage      text NOT NULL,
    detail     text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX deploy_events_deploy_idx ON deploy_events (deploy_id, created_at);

-- +goose Down
DROP TABLE IF EXISTS deploy_events;
DROP TABLE IF EXISTS deploys;
DROP TABLE IF EXISTS agents;
DROP TABLE IF EXISTS deploy_tokens;
DROP TABLE IF EXISTS environments;
DROP TABLE IF EXISTS apps;
DROP TABLE IF EXISTS workspaces;
