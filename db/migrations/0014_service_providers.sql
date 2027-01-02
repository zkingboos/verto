-- +goose Up
-- 2-layer Managed / Shared Services architecture:
-- Every service kind (postgres, redis, s3, sentry, monitoring_metrics,
-- monitoring_logs, registry) can be configured as either:
--   * external   — shared across clusters via a Cluster Targeting Rule
--                  (all / all_excluding / only).
--   * in_cluster — bound to a single cluster, reachable over ClusterIP DNS by
--                  that cluster's Verto Agent using admin credentials kept in
--                  in-cluster Kubernetes Secrets (central never stores them).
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
        kind IN (
            'postgres',
            'redis',
            's3',
            'sentry',
            'monitoring_metrics',
            'monitoring_logs',
            'registry'
        )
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

-- Defense-in-depth: platform-wide service provider configuration is not
-- accessible to the restricted verto_tenant role (RLS enabled with no tenant
-- policy fails closed for non-owner roles).
ALTER TABLE service_providers ENABLE ROW LEVEL SECURITY;

-- Track which service provider (and scope layer) backed each provisioned
-- managed resource so the UI and teardown paths know whether it lives
-- in-cluster or externally.
ALTER TABLE managed_resources
    ADD COLUMN provider_id uuid REFERENCES service_providers(id) ON DELETE SET NULL,
    ADD COLUMN provider_scope text NOT NULL DEFAULT '',
    ADD COLUMN provider_name text NOT NULL DEFAULT '';

-- Extend outbound-only agent RPC command kinds to support in-cluster
-- provisioning, deprovisioning, and registry pull-secret synchronization.
ALTER TABLE agent_commands DROP CONSTRAINT agent_commands_kind_check;
ALTER TABLE agent_commands ADD CONSTRAINT agent_commands_kind_check
    CHECK (kind IN ('health', 'logs', 'cluster', 'secrets', 'provision', 'deprovision', 'sync_registry_secret'));

-- +goose Down
ALTER TABLE agent_commands DROP CONSTRAINT agent_commands_kind_check;
ALTER TABLE agent_commands ADD CONSTRAINT agent_commands_kind_check
    CHECK (kind IN ('health', 'logs', 'cluster', 'secrets'));

ALTER TABLE managed_resources
    DROP COLUMN IF EXISTS provider_name,
    DROP COLUMN IF EXISTS provider_scope,
    DROP COLUMN IF EXISTS provider_id;

ALTER TABLE service_providers DISABLE ROW LEVEL SECURITY;
DROP TABLE IF EXISTS service_providers;
