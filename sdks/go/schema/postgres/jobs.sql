CREATE TABLE IF NOT EXISTS job_runs (
    id                BIGSERIAL PRIMARY KEY,
    created_at        TEXT NOT NULL,
    ended_at          TEXT,
    service           TEXT,
    environment       TEXT,
    instance          TEXT NOT NULL,
    version           TEXT,
    name              TEXT NOT NULL,
    queue             TEXT,
    run_id            TEXT,
    attempt           INTEGER,
    status            TEXT NOT NULL,
    duration_ms       DOUBLE PRECISION NOT NULL,
    wait_ms           DOUBLE PRECISION,
    error             TEXT,
    error_type        TEXT,
    request_id        TEXT,
    trace_id          TEXT,
    parent_request_id TEXT,
    args              TEXT
);
CREATE INDEX IF NOT EXISTS idx_job_runs_created_at ON job_runs (created_at);
CREATE INDEX IF NOT EXISTS idx_job_runs_name_created_at ON job_runs (name, created_at);
CREATE INDEX IF NOT EXISTS idx_job_runs_request_id ON job_runs (request_id);
