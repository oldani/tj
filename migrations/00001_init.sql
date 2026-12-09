-- tj's own tables. tj applies these before the app's migrations and records
-- them in tj_db_version; they only go forward, so there is no Down.

-- +goose Up

-- Background jobs (tj/queue). run_at is when a job may next run; while a worker
-- runs it, lease identifies that claim and run_at is when the claim expires.
CREATE TABLE tj_jobs (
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
CREATE INDEX tj_jobs_queue_run_at_idx ON tj_jobs (queue, run_at);
CREATE INDEX tj_jobs_run_at_idx ON tj_jobs (run_at);
CREATE INDEX tj_jobs_lease_idx ON tj_jobs (lease) WHERE lease IS NOT NULL;

CREATE TABLE tj_failed_jobs (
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
CREATE TABLE tj_job_schedules (
    name        text PRIMARY KEY,
    last_run_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Let's Encrypt certificate cache, used when TLS_DOMAINS is set.
CREATE TABLE tj_tls_certs (
    key        text PRIMARY KEY,
    data       bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
