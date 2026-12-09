-- +goose Up
CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    name          text NOT NULL DEFAULT '',
    email         text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- Cookie sessions and refresh tokens (tj/auth). Tokens are stored hashed.
CREATE TABLE sessions (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('cookie', 'refresh')),
    token_hash   bytea NOT NULL UNIQUE,
    family_id    uuid,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_family_id_idx ON sessions (family_id) WHERE family_id IS NOT NULL;

-- Let's Encrypt certificate cache, used when TLS_DOMAINS is set.
CREATE TABLE tls_certs (
    key        text PRIMARY KEY,
    data       bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Background jobs (tj/queue). run_at is when a job may next run; while a worker
-- runs it, lease identifies that claim and run_at is when the claim expires.
CREATE TABLE jobs (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    queue      text NOT NULL,
    job        text NOT NULL,
    payload    jsonb NOT NULL,
    attempts   int NOT NULL DEFAULT 0,
    run_at     timestamptz NOT NULL DEFAULT now(),
    lease      uuid,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX jobs_queue_run_at_idx ON jobs (queue, run_at);
CREATE INDEX jobs_run_at_idx ON jobs (run_at);
CREATE INDEX jobs_lease_idx ON jobs (lease) WHERE lease IS NOT NULL;

CREATE TABLE failed_jobs (
    id         uuid PRIMARY KEY,
    queue      text NOT NULL,
    job        text NOT NULL,
    payload    jsonb NOT NULL,
    attempts   int NOT NULL,
    error      text NOT NULL,
    created_at timestamptz NOT NULL,
    failed_at  timestamptz NOT NULL DEFAULT now()
);

-- Last run of each scheduled job, so only one worker queues each run.
CREATE TABLE job_schedules (
    name        text PRIMARY KEY,
    last_run_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE job_schedules;
DROP TABLE failed_jobs;
DROP TABLE jobs;
DROP TABLE tls_certs;
DROP TABLE sessions;
DROP TABLE users;
