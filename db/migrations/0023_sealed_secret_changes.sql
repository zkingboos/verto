-- +goose Up
-- Changing a SealedSecret key through a GitHub pull request.
--
-- Nothing secret is stored here: the browser seals the value with the
-- controller's public certificate, Verto only ever sees the ciphertext, and
-- only a SHA-256 of it is kept to recognise it in the cluster after the merge.

-- Repositories Verto may open pull requests in for an environment's
-- SealedSecrets. Empty = the feature is off for that environment.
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

-- One row per pull request Verto opened.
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
    -- SHA-256 (hex) of the new ciphertext: matched against the live
    -- SealedSecret to tell when the merged change reached the cluster.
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
CREATE INDEX sealed_secret_repos_workspace_id_idx ON sealed_secret_repos (workspace_id);
CREATE INDEX sealed_secret_changes_workspace_id_idx ON sealed_secret_changes (workspace_id);

CREATE TRIGGER set_workspace BEFORE INSERT ON sealed_secret_repos
    FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();
CREATE TRIGGER set_workspace BEFORE INSERT ON sealed_secret_changes
    FOR EACH ROW EXECUTE FUNCTION verto_set_workspace_from_environment();

ALTER TABLE sealed_secret_repos ENABLE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON sealed_secret_repos
    USING (workspace_id = verto_current_workspace()) WITH CHECK (workspace_id = verto_current_workspace());
ALTER TABLE sealed_secret_changes ENABLE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON sealed_secret_changes
    USING (workspace_id = verto_current_workspace()) WITH CHECK (workspace_id = verto_current_workspace());

GRANT SELECT, INSERT, UPDATE, DELETE ON sealed_secret_repos, sealed_secret_changes TO verto_tenant;

-- +goose Down
DROP TABLE sealed_secret_changes;
DROP TABLE sealed_secret_repos;
