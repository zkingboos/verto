-- Verto — canonical schema (read by sqlc).
-- Runtime source of truth: db/migrations/*.sql (goose). Keep in sync.
-- RLS policies, triggers and the verto_tenant role live in migration 0009_rls_workspace.sql.

CREATE TABLE workspaces (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name                text NOT NULL UNIQUE,
    cluster             text NOT NULL,
    base_domain         text NOT NULL,
    avatar_url          text NOT NULL DEFAULT '',
    avatar_data         bytea,
    avatar_content_type text NOT NULL DEFAULT '',
    created_at          timestamptz NOT NULL DEFAULT now()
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
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id         uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name           text NOT NULL,
    namespace      text NOT NULL,
    mode           text NOT NULL DEFAULT 'auto',
    branch         text NOT NULL DEFAULT '',
    image_template text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (app_id, name),
    CONSTRAINT environments_mode_check CHECK (mode IN ('auto', 'manual'))
);

CREATE UNIQUE INDEX environments_app_branch_unique_idx
    ON environments (app_id, lower(branch))
    WHERE branch <> '';

CREATE TABLE deploy_tokens (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id         uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    token_hash     text NOT NULL UNIQUE,
    environment_id uuid REFERENCES environments(id) ON DELETE CASCADE,
    revoked_at     timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE oidc_trust_policies (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id             uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workspace_id       uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    environment_id     uuid REFERENCES environments(id) ON DELETE CASCADE,
    repository         text NOT NULL,
    ref_pattern        text NOT NULL DEFAULT '',
    github_environment text NOT NULL DEFAULT '',
    actor              text NOT NULL DEFAULT '',
    revoked_at         timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX oidc_trust_policies_app_idx ON oidc_trust_policies (app_id);
CREATE INDEX oidc_trust_policies_repo_idx ON oidc_trust_policies (lower(repository)) WHERE revoked_at IS NULL;
CREATE INDEX oidc_trust_policies_workspace_id_idx ON oidc_trust_policies (workspace_id);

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
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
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
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    deploy_id    uuid NOT NULL REFERENCES deploys(id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    stage      text NOT NULL,
    detail     text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX deploy_events_deploy_idx ON deploy_events (deploy_id, created_at);

-- 2-layer Managed / Shared Services architecture:
-- Every service kind can be configured as external (with cluster targeting
-- rules) or in_cluster (bound to one cluster, credentials kept in-cluster).
CREATE TABLE service_providers (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name             text NOT NULL UNIQUE,
    kind             text NOT NULL,
    scope            text NOT NULL,
    cluster_name     text NOT NULL DEFAULT '',
    target_mode      text NOT NULL DEFAULT 'all',
    target_clusters  text[] NOT NULL DEFAULT '{}',
    endpoint         text NOT NULL DEFAULT '',
    secret_ref       text NOT NULL DEFAULT '',
    credentials_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    config_json      jsonb NOT NULL DEFAULT '{}'::jsonb,
    enabled          boolean NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT service_providers_kind_check CHECK (
        kind IN ('postgres', 'redis', 's3', 'sentry', 'monitoring_metrics', 'monitoring_logs', 'registry')
    ),
    CONSTRAINT service_providers_scope_check CHECK (scope IN ('external', 'in_cluster')),
    CONSTRAINT service_providers_target_mode_check CHECK (target_mode IN ('all', 'all_excluding', 'only')),
    CONSTRAINT service_providers_scope_cluster_check CHECK (
        (scope = 'in_cluster' AND cluster_name <> '' AND credentials_json = '{}'::jsonb)
        OR (scope = 'external' AND cluster_name = '')
    )
);

CREATE INDEX service_providers_kind_scope_idx ON service_providers (kind, scope) WHERE enabled = true;
CREATE INDEX service_providers_cluster_idx ON service_providers (cluster_name) WHERE scope = 'in_cluster';

-- Managed resources provisioned by the central or agent per environment
-- (Postgres database+user, Redis ACL user, Garage/S3 bucket+key). Credentials
-- are injected into deploys as a native Kubernetes Secret.
CREATE TABLE managed_resources (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    kind           text NOT NULL,
    name           text NOT NULL,
    access_key_id  text NOT NULL DEFAULT '',
    secret         text NOT NULL,
    ref            text NOT NULL DEFAULT '',
    provider_id    uuid REFERENCES service_providers(id) ON DELETE SET NULL,
    provider_scope text NOT NULL DEFAULT '',
    provider_name  text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, kind),
    CONSTRAINT managed_resources_kind_check CHECK (kind IN ('postgres', 'redis', 's3'))
);

-- Per-environment Cloudflare Access configuration. One row per environment
-- (no row = public/unconfigured). app_id/aud/policy_id are the ids returned by
-- the Cloudflare Access API and are updated on every change.
CREATE TABLE access_policies (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL UNIQUE REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    provider       text NOT NULL,
    allowed_emails text NOT NULL DEFAULT '',
    app_id         text NOT NULL DEFAULT '',
    aud            text NOT NULL DEFAULT '',
    policy_id      text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT access_policies_provider_check
        CHECK (provider IN ('public', 'otp', 'github', 'google'))
);

-- Values provisioned automatically for an environment by external integrations
-- (e.g. the GlitchTip/Sentry DSN injected into deploys).
CREATE TABLE environment_integrations (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    kind           text NOT NULL,
    external_id    text NOT NULL DEFAULT '',
    value          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, kind),
    CONSTRAINT environment_integrations_kind_check CHECK (kind IN ('glitchtip'))
);

-- UI operators who logged in via GitHub OAuth (single-operator v1: any
-- allowed org member is admin).
CREATE TABLE users (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    github_id  bigint NOT NULL UNIQUE,
    login      text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Per-environment plain variables saved from the UI and injected at deploy
-- time into the verto-managed Secret.
CREATE TABLE environment_variables (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    key            text NOT NULL,
    value          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, key)
);

-- Custom per-environment domains (host + path). The automatic wildcard
-- hostname is derived from the workspace base domain and not stored.
CREATE TABLE environment_domains (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    host           text NOT NULL,
    path           text NOT NULL DEFAULT '/',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, host, path)
);

-- Outbound-only agent RPC commands (health, logs, cluster snapshot, live
-- secrets inventory). The agent long-polls, executes read-only kubectl queries
-- and posts the result back.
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
    CONSTRAINT agent_commands_kind_check CHECK (kind IN ('health', 'logs', 'cluster', 'secrets', 'provision', 'deprovision', 'sync_registry_secret')),
    CONSTRAINT agent_commands_status_check CHECK (status IN ('pending', 'claimed', 'done', 'error'))
);

CREATE INDEX agent_commands_pending_idx ON agent_commands (cluster, created_at) WHERE status = 'pending';
CREATE INDEX agent_commands_latest_idx ON agent_commands (cluster, kind, completed_at DESC);

-- Pre-registered workspace base domains: hosts the operator pointed at a
-- cluster's ingress (manual DNS record or Cloudflare). Workspace creation only
-- accepts hosts from this registry.
CREATE TABLE managed_domains (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host       text NOT NULL UNIQUE,
    cluster    text NOT NULL,
    provider   text NOT NULL DEFAULT 'manual',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT managed_domains_provider_check CHECK (provider IN ('manual', 'cloudflare'))
);

-- Central-wide integration settings (interactive UI configuration); values
-- here take precedence over the bootstrap environment variables.
CREATE TABLE central_settings (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
