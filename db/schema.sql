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
    source         text NOT NULL DEFAULT '',
    source_repo    text NOT NULL DEFAULT '',
    deploy_token_id uuid REFERENCES deploy_tokens(id) ON DELETE SET NULL,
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

-- Per-environment access configuration (Cloudflare Access providers or the
-- native verto_access ForwardAuth mode). One row per environment (no row =
-- public/unconfigured). app_id/aud/policy_id are the ids returned by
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
    required_permission text NOT NULL DEFAULT 'project:read',
    CONSTRAINT access_policies_provider_check
        CHECK (provider IN ('public', 'otp', 'github', 'google', 'verto_access'))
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

-- UI users who logged in via GitHub OAuth. Super admins bypass RBAC; everyone
-- else is authorized through permission_grants.
CREATE TABLE users (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    github_id      bigint NOT NULL UNIQUE,
    login          text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    avatar_url     text NOT NULL DEFAULT '',
    is_super_admin boolean NOT NULL DEFAULT false,
    status         text NOT NULL DEFAULT 'active',
    last_login_at  timestamptz,
    CONSTRAINT users_status_check CHECK (status IN ('active', 'disabled'))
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

-- Repositories Verto may open SealedSecret pull requests in, per environment.
CREATE TABLE sealed_secret_repos (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id   uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    repo           text NOT NULL,
    added_by       text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, repo),
    CONSTRAINT sealed_secret_repos_repo_check CHECK (repo ~ '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$')
);

-- Pull requests opened to change a SealedSecret key. Only a hash of the new
-- ciphertext is kept; the value itself never reaches the central.
CREATE TABLE sealed_secret_changes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id    uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    workspace_id      uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    secret_name       text NOT NULL,
    key_name          text NOT NULL,
    operation         text NOT NULL,
    repo              text NOT NULL,
    base_branch       text NOT NULL,
    branch            text NOT NULL,
    pr_number         integer NOT NULL,
    pr_url            text NOT NULL,
    files             text[] NOT NULL DEFAULT '{}',
    ciphertext_sha256 text NOT NULL,
    state             text NOT NULL DEFAULT 'open',
    actor             text NOT NULL DEFAULT '',
    merged_at         timestamptz,
    applied_at        timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    checked_at        timestamptz,
    CONSTRAINT sealed_secret_changes_operation_check CHECK (operation IN ('update', 'add')),
    CONSTRAINT sealed_secret_changes_state_check CHECK (state IN ('open', 'merged', 'closed'))
);

CREATE INDEX sealed_secret_changes_environment_idx ON sealed_secret_changes (environment_id, created_at DESC);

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

-- Invitations by GitHub username; permissions are pre-assigned through
-- permission_grants.invitation_id and move to the user on first login.
CREATE TABLE user_invitations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    login       text NOT NULL,
    github_id   bigint NOT NULL,
    avatar_url  text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'pending',
    invited_by  uuid REFERENCES users(id) ON DELETE SET NULL,
    accepted_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    accepted_at timestamptz,
    CONSTRAINT user_invitations_status_check CHECK (status IN ('pending', 'accepted', 'revoked'))
);

CREATE UNIQUE INDEX user_invitations_pending_idx ON user_invitations (github_id) WHERE status = 'pending';

-- Scoped permission grants. Permission keys come from the internal/rbac
-- catalog; a parent key grants every child below it on the same scope.
CREATE TABLE permission_grants (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid REFERENCES users(id) ON DELETE CASCADE,
    invitation_id uuid REFERENCES user_invitations(id) ON DELETE CASCADE,
    permission    text NOT NULL,
    scope         text NOT NULL,
    workspace_id  uuid REFERENCES workspaces(id) ON DELETE CASCADE,
    app_id        uuid REFERENCES apps(id) ON DELETE CASCADE,
    created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT permission_grants_subject_check CHECK ((user_id IS NULL) <> (invitation_id IS NULL)),
    CONSTRAINT permission_grants_scope_check CHECK (
        (scope = 'global' AND workspace_id IS NULL AND app_id IS NULL)
        OR (scope = 'workspace' AND workspace_id IS NOT NULL AND app_id IS NULL)
        OR (scope = 'project' AND workspace_id IS NULL AND app_id IS NOT NULL)
    )
);

CREATE INDEX permission_grants_user_idx ON permission_grants (user_id);
CREATE INDEX permission_grants_invitation_idx ON permission_grants (invitation_id);

-- Append-only trail of mutating requests (and explicitly marked reads).
-- Actor columns are plain text on purpose: entries outlive their actors.
CREATE TABLE audit_logs (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_type    text NOT NULL,
    actor_id      text NOT NULL DEFAULT '',
    actor_name    text NOT NULL DEFAULT '',
    method        text NOT NULL,
    path          text NOT NULL,
    action        text NOT NULL DEFAULT '',
    resource_type text NOT NULL DEFAULT '',
    resource_id   text NOT NULL DEFAULT '',
    status_code   integer NOT NULL,
    ip            text NOT NULL DEFAULT '',
    user_agent    text NOT NULL DEFAULT '',
    metadata_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    -- false: the caller was unauthenticated or had no access to anything. Such
    -- rows are rate limited and kept for a shorter time.
    verified      boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT audit_logs_actor_type_check CHECK (actor_type IN ('user', 'oidc', 'deploy_token', 'system'))
);

CREATE INDEX audit_logs_created_at_idx ON audit_logs (created_at DESC);

-- Tickets of the Verto Access login handshake that were already redeemed: each
-- one works once, across all replicas. Rows are dropped once expired.
CREATE TABLE access_tickets_used (
    id         text PRIMARY KEY,
    expires_at timestamptz NOT NULL
);

-- Scheduled S3 logical backups. Instance-local (never part of an archive):
-- see migration 0018_backups.sql.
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
