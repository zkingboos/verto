-- +goose Up
-- Per-workspace row-level security for tenant data.
--
-- Every tenant-scoped table gets a denormalized workspace_id (backfilled from
-- its parent and filled on insert by BEFORE INSERT triggers, so existing
-- inserts keep working), an index on it, and a workspace_isolation RLS policy
-- comparing workspace_id (or id for workspaces) with
-- verto_current_workspace() = current_setting('verto.workspace_id')::uuid.
-- When the scope is unset, current_setting(..., true) is NULL and the policy
-- fails closed (no rows visible / writes rejected).
--
-- Existing central connections that are table owners or superusers keep
-- bypassing RLS (owner mode); the migration also creates a NOLOGIN
-- verto_tenant group role with tenant-table grants so a restricted runtime
-- login role (GRANT verto_tenant TO verto_app) can be scoped per transaction
-- with store.WithWorkspaceScope.

ALTER TABLE environments ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE deploy_tokens ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE deploys ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE deploy_events ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE managed_resources ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE environment_variables ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE environment_domains ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE access_policies ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE environment_integrations ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;

UPDATE environments e SET workspace_id = a.workspace_id FROM apps a WHERE a.id = e.app_id AND e.workspace_id IS NULL;
UPDATE deploy_tokens t SET workspace_id = a.workspace_id FROM apps a WHERE a.id = t.app_id AND t.workspace_id IS NULL;
UPDATE deploys d SET workspace_id = e.workspace_id FROM environments e WHERE e.id = d.environment_id AND d.workspace_id IS NULL;
UPDATE deploy_events ev SET workspace_id = d.workspace_id FROM deploys d WHERE d.id = ev.deploy_id AND ev.workspace_id IS NULL;
UPDATE managed_resources mr SET workspace_id = e.workspace_id FROM environments e WHERE e.id = mr.environment_id AND mr.workspace_id IS NULL;
UPDATE environment_variables v SET workspace_id = e.workspace_id FROM environments e WHERE e.id = v.environment_id AND v.workspace_id IS NULL;
UPDATE environment_domains d SET workspace_id = e.workspace_id FROM environments e WHERE e.id = d.environment_id AND d.workspace_id IS NULL;
UPDATE access_policies p SET workspace_id = e.workspace_id FROM environments e WHERE e.id = p.environment_id AND p.workspace_id IS NULL;
UPDATE environment_integrations i SET workspace_id = e.workspace_id FROM environments e WHERE e.id = i.environment_id AND i.workspace_id IS NULL;

ALTER TABLE environments ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE deploy_tokens ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE deploys ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE deploy_events ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE managed_resources ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE environment_variables ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE environment_domains ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE access_policies ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE environment_integrations ALTER COLUMN workspace_id SET NOT NULL;

CREATE INDEX environments_workspace_id_idx ON environments (workspace_id);
CREATE INDEX deploy_tokens_workspace_id_idx ON deploy_tokens (workspace_id);
CREATE INDEX deploys_workspace_id_idx ON deploys (workspace_id);
CREATE INDEX deploy_events_workspace_id_idx ON deploy_events (workspace_id);
CREATE INDEX managed_resources_workspace_id_idx ON managed_resources (workspace_id);
CREATE INDEX environment_variables_workspace_id_idx ON environment_variables (workspace_id);
CREATE INDEX environment_domains_workspace_id_idx ON environment_domains (workspace_id);
CREATE INDEX access_policies_workspace_id_idx ON access_policies (workspace_id);
CREATE INDEX environment_integrations_workspace_id_idx ON environment_integrations (workspace_id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_current_workspace() RETURNS uuid
LANGUAGE sql STABLE AS $$
  SELECT NULLIF(current_setting('verto.workspace_id', true), '')::uuid
$$;
-- +goose StatementEnd

-- Trigger functions are SECURITY DEFINER so the parent lookup (apps,
-- environments, deploys) is not itself filtered by the caller's RLS scope;
-- the resulting workspace_id is still checked by the WITH CHECK policy.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_set_workspace_from_app() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
  IF NEW.workspace_id IS NULL THEN
    SELECT workspace_id INTO NEW.workspace_id FROM apps WHERE id = NEW.app_id;
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_set_workspace_from_environment() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
  IF NEW.workspace_id IS NULL THEN
    SELECT workspace_id INTO NEW.workspace_id FROM environments WHERE id = NEW.environment_id;
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_set_workspace_from_deploy() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
  IF NEW.workspace_id IS NULL THEN
    SELECT workspace_id INTO NEW.workspace_id FROM deploys WHERE id = NEW.deploy_id;
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER set_workspace BEFORE INSERT ON environments FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_app();
CREATE TRIGGER set_workspace BEFORE INSERT ON deploy_tokens FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_app();
CREATE TRIGGER set_workspace BEFORE INSERT ON deploys FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON deploy_events FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_deploy();
CREATE TRIGGER set_workspace BEFORE INSERT ON managed_resources FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON environment_variables FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON environment_domains FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON access_policies FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON environment_integrations FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();

-- +goose StatementBegin
DO $$
DECLARE
  t text;
  tenant_tables text[] := ARRAY[
    'apps', 'environments', 'deploy_tokens', 'deploys', 'deploy_events',
    'managed_resources', 'environment_variables', 'environment_domains',
    'access_policies', 'environment_integrations'
  ];
BEGIN
  FOREACH t IN ARRAY tenant_tables LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format(
      'CREATE POLICY workspace_isolation ON %I USING (workspace_id = verto_current_workspace()) WITH CHECK (workspace_id = verto_current_workspace())',
      t
    );
  END LOOP;
END;
$$;
-- +goose StatementEnd

ALTER TABLE workspaces ENABLE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON workspaces
  USING (id = verto_current_workspace())
  WITH CHECK (id = verto_current_workspace());

-- Restricted runtime group role: login roles granted this role only see/write
-- the workspace set by set_config('verto.workspace_id', ..., true).
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'verto_tenant') THEN
    CREATE ROLE verto_tenant NOLOGIN;
  END IF;
END;
$$;
-- +goose StatementEnd
GRANT USAGE ON SCHEMA public TO verto_tenant;
GRANT SELECT ON workspaces TO verto_tenant;
GRANT SELECT, INSERT, UPDATE, DELETE ON apps, environments, deploy_tokens, deploys, deploy_events,
  managed_resources, environment_variables, environment_domains, access_policies, environment_integrations
  TO verto_tenant;
GRANT EXECUTE ON FUNCTION verto_current_workspace() TO verto_tenant;

-- +goose Down
ALTER TABLE workspaces DISABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS workspace_isolation ON workspaces;

-- +goose StatementBegin
DO $$
DECLARE
  t text;
  tenant_tables text[] := ARRAY[
    'apps', 'environments', 'deploy_tokens', 'deploys', 'deploy_events',
    'managed_resources', 'environment_variables', 'environment_domains',
    'access_policies', 'environment_integrations'
  ];
BEGIN
  FOREACH t IN ARRAY tenant_tables LOOP
    EXECUTE format('DROP POLICY IF EXISTS workspace_isolation ON %I', t);
    EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', t);
  END LOOP;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS set_workspace ON environments;
DROP TRIGGER IF EXISTS set_workspace ON deploy_tokens;
DROP TRIGGER IF EXISTS set_workspace ON deploys;
DROP TRIGGER IF EXISTS set_workspace ON deploy_events;
DROP TRIGGER IF EXISTS set_workspace ON managed_resources;
DROP TRIGGER IF EXISTS set_workspace ON environment_variables;
DROP TRIGGER IF EXISTS set_workspace ON environment_domains;
DROP TRIGGER IF EXISTS set_workspace ON access_policies;
DROP TRIGGER IF EXISTS set_workspace ON environment_integrations;
DROP FUNCTION IF EXISTS verto_set_workspace_from_app();
DROP FUNCTION IF EXISTS verto_set_workspace_from_environment();
DROP FUNCTION IF EXISTS verto_set_workspace_from_deploy();
DROP FUNCTION IF EXISTS verto_current_workspace();

ALTER TABLE environments DROP COLUMN workspace_id;
ALTER TABLE deploy_tokens DROP COLUMN workspace_id;
ALTER TABLE deploys DROP COLUMN workspace_id;
ALTER TABLE deploy_events DROP COLUMN workspace_id;
ALTER TABLE managed_resources DROP COLUMN workspace_id;
ALTER TABLE environment_variables DROP COLUMN workspace_id;
ALTER TABLE environment_domains DROP COLUMN workspace_id;
ALTER TABLE access_policies DROP COLUMN workspace_id;
ALTER TABLE environment_integrations DROP COLUMN workspace_id;
