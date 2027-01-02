-- +goose Up
-- Hierarchical RBAC, invitations, first-access onboarding, audit trail and
-- Verto-native (ForwardAuth) environment access.

ALTER TABLE users
    ADD COLUMN avatar_url     text NOT NULL DEFAULT '',
    ADD COLUMN is_super_admin boolean NOT NULL DEFAULT false,
    ADD COLUMN status         text NOT NULL DEFAULT 'active',
    ADD COLUMN last_login_at  timestamptz,
    ADD CONSTRAINT users_status_check CHECK (status IN ('active', 'disabled'));

-- Before this migration every operator who could log in was an administrator:
-- keep that access for existing accounts and treat the instance as set up.
UPDATE users SET is_super_admin = true;
INSERT INTO central_settings (key, value)
SELECT 'setup_completed', 'true' WHERE EXISTS (SELECT 1 FROM users)
ON CONFLICT (key) DO NOTHING;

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

-- Central-only tables: RLS without a policy fails closed for the restricted
-- verto_tenant role.
ALTER TABLE user_invitations ENABLE ROW LEVEL SECURITY;
ALTER TABLE permission_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE access_tickets_used ENABLE ROW LEVEL SECURITY;

-- Per-environment access gains the Verto-native ForwardAuth mode plus the
-- permission a signed-in user needs on the environment's project.
ALTER TABLE access_policies DROP CONSTRAINT access_policies_provider_check;
ALTER TABLE access_policies
    ADD COLUMN required_permission text NOT NULL DEFAULT 'project:read',
    ADD CONSTRAINT access_policies_provider_check
        CHECK (provider IN ('public', 'otp', 'github', 'google', 'verto_access'));

-- +goose Down
DELETE FROM access_policies WHERE provider = 'verto_access';
ALTER TABLE access_policies DROP CONSTRAINT access_policies_provider_check;
ALTER TABLE access_policies
    DROP COLUMN required_permission,
    ADD CONSTRAINT access_policies_provider_check
        CHECK (provider IN ('public', 'otp', 'github', 'google'));
DROP TABLE access_tickets_used;
DROP TABLE audit_logs;
DROP TABLE permission_grants;
DROP TABLE user_invitations;
DELETE FROM central_settings WHERE key IN ('setup_completed', 'setup_token');
ALTER TABLE users
    DROP CONSTRAINT users_status_check,
    DROP COLUMN last_login_at,
    DROP COLUMN status,
    DROP COLUMN is_super_admin,
    DROP COLUMN avatar_url;
