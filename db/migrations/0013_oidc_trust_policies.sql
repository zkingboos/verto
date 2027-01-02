-- +goose Up
-- GitHub Actions OIDC trust policies: keyless deploy authentication bound to
-- an app (and optionally a specific Verto environment), matching verified JWT
-- claims (repository, optional ref pattern, GitHub environment, actor).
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

CREATE TRIGGER set_workspace BEFORE INSERT ON oidc_trust_policies
    FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_app();

ALTER TABLE oidc_trust_policies ENABLE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON oidc_trust_policies
    USING (workspace_id = verto_current_workspace())
    WITH CHECK (workspace_id = verto_current_workspace());

GRANT SELECT, INSERT, UPDATE, DELETE ON oidc_trust_policies TO verto_tenant;

-- +goose Down
DROP POLICY IF EXISTS workspace_isolation ON oidc_trust_policies;
ALTER TABLE oidc_trust_policies DISABLE ROW LEVEL SECURITY;
DROP TRIGGER IF EXISTS set_workspace ON oidc_trust_policies;
DROP TABLE IF EXISTS oidc_trust_policies;
