-- +goose Up

-- Cookie sessions and refresh tokens (tj/auth). Tokens are stored hashed.
-- tj's migrations run before the app's, so user_id has no foreign key to the
-- app's users table; tj/auth ignores sessions whose user is gone and
-- PruneSessions deletes them.
CREATE TABLE tj_sessions (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id      uuid NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('cookie', 'refresh')),
    token_hash   bytea NOT NULL UNIQUE,
    family_id    uuid,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tj_sessions_user_id_idx ON tj_sessions (user_id);
CREATE INDEX tj_sessions_family_id_idx ON tj_sessions (family_id) WHERE family_id IS NOT NULL;
