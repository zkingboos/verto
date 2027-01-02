-- +goose Up
-- Namespace ownership: every Kubernetes namespace of a cluster belongs to
-- exactly one workspace (the first one to use it). The UNIQUE constraint on
-- (cluster, namespace) is the database-enforced uniqueness; id is the first
-- column primary key to match Verto's backup snapshot ordering.
CREATE TABLE namespace_owners (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster      text NOT NULL,
    namespace    text NOT NULL,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (cluster, namespace)
);

CREATE INDEX namespace_owners_workspace_id_idx ON namespace_owners (workspace_id);

-- Backfill: the workspace whose environment used each namespace first
-- (oldest created_at, id as tie-break) becomes its owner. Nothing is deleted
-- or moved: environments of other workspaces that share a namespace keep
-- existing but are refused at deploy time (see internal/deploy).
INSERT INTO namespace_owners (cluster, namespace, workspace_id, created_at)
SELECT DISTINCT ON (w.cluster, e.namespace) w.cluster, e.namespace, e.workspace_id, e.created_at
FROM environments e
JOIN workspaces w ON w.id = e.workspace_id
ORDER BY w.cluster, e.namespace, e.created_at, e.id;

-- Claim on insert / namespace change: the first workspace to use a namespace
-- owns it; a different workspace is rejected with SQLSTATE VN001. Runs after
-- the set_workspace trigger (triggers fire alphabetically) so workspace_id is
-- filled. SECURITY DEFINER so it also works for the RLS-scoped runtime role.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_claim_namespace() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
    v_cluster text;
    v_owner   uuid;
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.namespace = OLD.namespace THEN
        RETURN NEW;
    END IF;
    SELECT cluster INTO v_cluster FROM workspaces WHERE id = NEW.workspace_id;
    INSERT INTO namespace_owners (cluster, namespace, workspace_id)
    VALUES (v_cluster, NEW.namespace, NEW.workspace_id)
    ON CONFLICT (cluster, namespace) DO NOTHING;
    SELECT workspace_id INTO v_owner FROM namespace_owners
    WHERE cluster = v_cluster AND namespace = NEW.namespace;
    IF v_owner <> NEW.workspace_id THEN
        RAISE EXCEPTION 'namespace % is owned by another workspace on cluster %', NEW.namespace, v_cluster
            USING ERRCODE = 'VN001';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_claim_namespace BEFORE INSERT OR UPDATE OF namespace ON environments
FOR EACH ROW EXECUTE FUNCTION verto_claim_namespace();

-- Release when the owner's last environment using the namespace goes away
-- (delete or namespace change). If environments of other workspaces still
-- use it (pre-existing conflict), the oldest of them becomes the new owner.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_release_namespace() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
    v_cluster text;
BEGIN
    SELECT cluster INTO v_cluster FROM workspaces WHERE id = OLD.workspace_id;
    IF v_cluster IS NULL THEN
        RETURN NULL; -- workspace is being deleted; namespace_owners cascades
    END IF;
    IF EXISTS (SELECT 1 FROM environments e
               WHERE e.workspace_id = OLD.workspace_id AND e.namespace = OLD.namespace AND e.id <> OLD.id) THEN
        RETURN NULL;
    END IF;
    DELETE FROM namespace_owners
    WHERE cluster = v_cluster AND namespace = OLD.namespace AND workspace_id = OLD.workspace_id;
    INSERT INTO namespace_owners (cluster, namespace, workspace_id, created_at)
    SELECT w.cluster, e.namespace, e.workspace_id, e.created_at
    FROM environments e JOIN workspaces w ON w.id = e.workspace_id
    WHERE w.cluster = v_cluster AND e.namespace = OLD.namespace AND e.id <> OLD.id
    ORDER BY e.created_at, e.id LIMIT 1
    ON CONFLICT (cluster, namespace) DO NOTHING;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_release_namespace AFTER DELETE OR UPDATE OF namespace ON environments
FOR EACH ROW EXECUTE FUNCTION verto_release_namespace();

-- +goose Down
DROP TRIGGER IF EXISTS verto_release_namespace ON environments;
DROP TRIGGER IF EXISTS verto_claim_namespace ON environments;
DROP FUNCTION IF EXISTS verto_release_namespace();
DROP FUNCTION IF EXISTS verto_claim_namespace();
DROP TABLE IF EXISTS namespace_owners;
