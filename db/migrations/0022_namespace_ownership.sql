-- +goose Up
-- Namespace ownership: every Kubernetes namespace of a cluster belongs to
-- exactly one workspace (the first one to use it). The UNIQUE constraint on
-- (cluster, namespace) is the database-enforced uniqueness; id is the first
-- column primary key to match Verto's backup snapshot ordering.
CREATE TABLE namespace_owners (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster      text NOT NULL,
    namespace    text NOT NULL CHECK (namespace = lower(btrim(namespace)) AND namespace <> ''),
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
SELECT DISTINCT ON (w.cluster, lower(btrim(e.namespace))) w.cluster, lower(btrim(e.namespace)), e.workspace_id, e.created_at
FROM environments e
JOIN workspaces w ON w.id = e.workspace_id
ORDER BY w.cluster, lower(btrim(e.namespace)), e.created_at, e.id;

-- Restore-mode guard: backup.Apply sets verto.restore_mode = 'on' inside its
-- transaction so pre-existing conflicts and pre-0022 shared namespaces can be
-- loaded with COPY. Only superusers, bypassrls roles, or the table owner of
-- environments may activate it (session_user is checked because trigger
-- functions are SECURITY DEFINER), so a verto_tenant session cannot bypass
-- ownership triggers.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_is_restore_mode() RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT current_setting('verto.restore_mode', true) = 'on'
       AND EXISTS (
           SELECT 1 FROM pg_catalog.pg_roles r
           WHERE r.rolname = session_user
             AND (r.rolsuper OR r.rolbypassrls
                  OR r.oid = (SELECT relowner FROM pg_catalog.pg_class WHERE oid = 'public.environments'::regclass))
       )
$$;
-- +goose StatementEnd

-- Transaction-scoped advisory lock per (cluster, namespace) to serialize
-- concurrent claim/release/promote operations under READ COMMITTED. Uses the
-- two-int4 overload so its keyspace is disjoint from bigint advisory locks
-- such as backup.lockKey.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_lock_namespace(p_cluster text, p_namespace text) RETURNS void
LANGUAGE sql AS $$
    SELECT pg_advisory_xact_lock(hashtext('verto:ns:' || p_cluster), hashtext(p_namespace))
$$;
-- +goose StatementEnd

-- Non-leaking ownership availability check for RLS-scoped verto_tenant callers:
-- returns only whether workspace p_workspace_id may use (p_cluster, p_namespace)
-- without exposing the owning workspace's id or name.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_namespace_available(p_cluster text, p_namespace text, p_workspace_id uuid)
RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
    SELECT NOT EXISTS (
        SELECT 1 FROM namespace_owners
        WHERE cluster = p_cluster
          AND namespace = lower(btrim(p_namespace))
          AND workspace_id <> p_workspace_id
    )
$$;
-- +goose StatementEnd

-- Claim on insert / namespace change: validate DNS-1123 lowercase label, lock
-- (cluster, namespace) in deterministic order on UPDATE, and enforce that the
-- first workspace to use a namespace owns it; a different workspace (or a
-- missing owner row) is rejected with SQLSTATE VN001. Runs after the
-- set_workspace trigger (triggers fire alphabetically) so workspace_id is
-- filled. SECURITY DEFINER so it also works for the RLS-scoped runtime role.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_claim_namespace() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
    v_cluster text;
    v_owner   uuid;
    v_new_ns  text;
    v_old_ns  text;
BEGIN
    IF verto_is_restore_mode() THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.namespace IS NOT DISTINCT FROM OLD.namespace THEN
        RETURN NEW;
    END IF;
    IF NEW.namespace IS NULL OR NEW.namespace !~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$' THEN
        RAISE EXCEPTION 'invalid namespace %: must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$', NEW.namespace
            USING ERRCODE = '22023';
    END IF;
    SELECT cluster INTO v_cluster FROM workspaces WHERE id = NEW.workspace_id;
    IF v_cluster IS NULL THEN
        RAISE EXCEPTION 'workspace % not found', NEW.workspace_id
            USING ERRCODE = '23503';
    END IF;
    v_new_ns := lower(btrim(NEW.namespace));
    IF TG_OP = 'UPDATE' THEN
        v_old_ns := lower(btrim(OLD.namespace));
        IF v_old_ns <= v_new_ns THEN
            PERFORM verto_lock_namespace(v_cluster, v_old_ns);
            IF v_old_ns <> v_new_ns THEN
                PERFORM verto_lock_namespace(v_cluster, v_new_ns);
            END IF;
        ELSE
            PERFORM verto_lock_namespace(v_cluster, v_new_ns);
            PERFORM verto_lock_namespace(v_cluster, v_old_ns);
        END IF;
    ELSE
        PERFORM verto_lock_namespace(v_cluster, v_new_ns);
    END IF;
    INSERT INTO namespace_owners (cluster, namespace, workspace_id)
    VALUES (v_cluster, v_new_ns, NEW.workspace_id)
    ON CONFLICT (cluster, namespace) DO NOTHING;
    SELECT workspace_id INTO v_owner FROM namespace_owners
    WHERE cluster = v_cluster AND namespace = v_new_ns;
    IF v_owner IS DISTINCT FROM NEW.workspace_id THEN
        RAISE EXCEPTION 'namespace % is owned by another workspace on cluster %', v_new_ns, v_cluster
            USING ERRCODE = 'VN001';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_claim_namespace BEFORE INSERT OR UPDATE OF namespace ON environments
FOR EACH ROW EXECUTE FUNCTION verto_claim_namespace();

-- Release when the owner's last environment using the namespace goes away
-- (delete or namespace change). No-op UPDATE OF namespace is ignored.
-- Promotion of the oldest remaining conflicting workspace is performed by
-- verto_promote_namespace_owner() (AFTER DELETE ON namespace_owners) so both
-- environment deletion and workspace deletion share the same path.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_release_namespace() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
    v_cluster text;
    v_old_ns  text;
BEGIN
    IF verto_is_restore_mode() THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.namespace IS NOT DISTINCT FROM OLD.namespace THEN
        RETURN NULL;
    END IF;
    SELECT cluster INTO v_cluster FROM workspaces WHERE id = OLD.workspace_id;
    IF v_cluster IS NULL THEN
        RETURN NULL; -- workspace is being deleted; cascade triggers promote
    END IF;
    v_old_ns := lower(btrim(OLD.namespace));
    PERFORM verto_lock_namespace(v_cluster, v_old_ns);
    IF EXISTS (SELECT 1 FROM environments e
               WHERE e.workspace_id = OLD.workspace_id
                 AND lower(btrim(e.namespace)) = v_old_ns
                 AND e.id <> OLD.id) THEN
        RETURN NULL;
    END IF;
    DELETE FROM namespace_owners
    WHERE cluster = v_cluster AND namespace = v_old_ns AND workspace_id = OLD.workspace_id;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_release_namespace AFTER DELETE OR UPDATE OF namespace ON environments
FOR EACH ROW EXECUTE FUNCTION verto_release_namespace();

-- Lock all owned namespaces of a workspace in deterministic order before
-- deleting it, preventing deadlocks across concurrent workspace deletions and
-- serializing against concurrent claims/releases.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_lock_workspace_namespaces() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    IF verto_is_restore_mode() THEN
        RETURN OLD;
    END IF;
    PERFORM verto_lock_namespace(o.cluster, o.namespace)
    FROM namespace_owners o
    WHERE o.workspace_id = OLD.id
    ORDER BY o.cluster, o.namespace;
    RETURN OLD;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_lock_workspace_namespaces BEFORE DELETE ON workspaces
FOR EACH ROW EXECUTE FUNCTION verto_lock_workspace_namespaces();

-- Promote the oldest remaining conflicting workspace whenever an ownership row
-- is deleted (either via verto_release_namespace or via ON DELETE CASCADE from
-- workspaces). Skips promotion if the previous owner still exists and still
-- holds live environments in that namespace.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_promote_namespace_owner() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    IF verto_is_restore_mode() THEN
        RETURN NULL;
    END IF;
    PERFORM verto_lock_namespace(OLD.cluster, OLD.namespace);
    IF EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
       AND EXISTS (SELECT 1 FROM environments e
                   WHERE e.workspace_id = OLD.workspace_id
                     AND lower(btrim(e.namespace)) = OLD.namespace) THEN
        RETURN NULL;
    END IF;
    INSERT INTO namespace_owners (cluster, namespace, workspace_id, created_at)
    SELECT w.cluster, lower(btrim(e.namespace)), e.workspace_id, e.created_at
    FROM environments e
    JOIN workspaces w ON w.id = e.workspace_id
    WHERE w.cluster = OLD.cluster
      AND lower(btrim(e.namespace)) = OLD.namespace
      AND e.workspace_id <> OLD.workspace_id
    ORDER BY e.created_at, e.id
    LIMIT 1
    ON CONFLICT (cluster, namespace) DO NOTHING;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_promote_namespace_owner AFTER DELETE ON namespace_owners
FOR EACH ROW EXECUTE FUNCTION verto_promote_namespace_owner();

-- Guard denormalized namespace_owners.cluster against cluster changes on a
-- workspace that already has environments or owned namespaces.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION verto_guard_workspace_cluster() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    IF verto_is_restore_mode() THEN
        RETURN NEW;
    END IF;
    IF NEW.cluster IS NOT DISTINCT FROM OLD.cluster THEN
        RETURN NEW;
    END IF;
    IF EXISTS (SELECT 1 FROM environments WHERE workspace_id = OLD.id)
       OR EXISTS (SELECT 1 FROM namespace_owners WHERE workspace_id = OLD.id) THEN
        RAISE EXCEPTION 'cannot change cluster of workspace % while it has environments or owned namespaces', OLD.id
            USING ERRCODE = 'VN002';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER verto_guard_workspace_cluster BEFORE UPDATE OF cluster ON workspaces
FOR EACH ROW EXECUTE FUNCTION verto_guard_workspace_cluster();

-- Row-level security and runtime role grants matching migration 0009.
ALTER TABLE namespace_owners ENABLE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON namespace_owners
    USING (workspace_id = verto_current_workspace())
    WITH CHECK (workspace_id = verto_current_workspace());

GRANT SELECT, INSERT, UPDATE, DELETE ON namespace_owners TO verto_tenant;
GRANT EXECUTE ON FUNCTION verto_namespace_available(text, text, uuid) TO verto_tenant;

-- +goose Down
DROP TRIGGER IF EXISTS verto_guard_workspace_cluster ON workspaces;
DROP TRIGGER IF EXISTS verto_promote_namespace_owner ON namespace_owners;
DROP TRIGGER IF EXISTS verto_lock_workspace_namespaces ON workspaces;
DROP TRIGGER IF EXISTS verto_release_namespace ON environments;
DROP TRIGGER IF EXISTS verto_claim_namespace ON environments;
DROP FUNCTION IF EXISTS verto_guard_workspace_cluster();
DROP FUNCTION IF EXISTS verto_promote_namespace_owner();
DROP FUNCTION IF EXISTS verto_lock_workspace_namespaces();
DROP FUNCTION IF EXISTS verto_release_namespace();
DROP FUNCTION IF EXISTS verto_claim_namespace();
DROP FUNCTION IF EXISTS verto_namespace_available(text, text, uuid);
DROP FUNCTION IF EXISTS verto_lock_namespace(text, text);
DROP FUNCTION IF EXISTS verto_is_restore_mode();
DROP TABLE IF EXISTS namespace_owners;
