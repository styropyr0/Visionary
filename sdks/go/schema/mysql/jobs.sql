CREATE TABLE IF NOT EXISTS job_runs (
    id                BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    created_at        VARCHAR(32) NOT NULL,
    ended_at          VARCHAR(32),
    service           VARCHAR(255),
    environment       VARCHAR(64),
    instance          VARCHAR(255) NOT NULL,
    version           VARCHAR(255),
    name              VARCHAR(255) NOT NULL,
    queue             VARCHAR(255),
    run_id            VARCHAR(255),
    attempt           INTEGER,
    status            VARCHAR(16) NOT NULL,
    duration_ms       DOUBLE NOT NULL,
    wait_ms           DOUBLE,
    error             TEXT,
    error_type        VARCHAR(255),
    request_id        VARCHAR(128),
    trace_id          VARCHAR(64),
    parent_request_id VARCHAR(128),
    args              TEXT
) CHARACTER SET utf8mb4;
CREATE INDEX idx_job_runs_created_at ON job_runs (created_at);
CREATE INDEX idx_job_runs_name_created_at ON job_runs (name, created_at);
CREATE INDEX idx_job_runs_request_id ON job_runs (request_id);
