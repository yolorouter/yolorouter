-- migrations/sqlite/00061_probe_task_rows.sql
--
-- SQLite mirror of migrations/postgres/00061_probe_task_rows.sql
-- (INTEGER stands in for the twin's BIGINT; the payloads are the same).
-- See the postgres twin's header note for the full column contract.
--
-- SQLite cannot drop a single column constraint in place, so relaxing
-- api_key_id's NOT NULL rebuilds the table: create the same table with the
-- api_key_id constraint gone and the three new columns declared, copy
-- every row (the new columns are omitted from the copy on purpose — their
-- declared defaults write exactly what the migration promises: 'relay',
-- NULL, NULL), swap names, and recreate every index. Explicit column
-- lists guard against column-order drift.

-- +goose Up
CREATE TABLE video_tasks_rebuilt (
    id                     TEXT PRIMARY KEY,
    api_key_id             INTEGER NULL,
    model_id               INTEGER NOT NULL,
    model_name             TEXT NOT NULL DEFAULT '',
    candidate_id           INTEGER NOT NULL,
    provider_id            INTEGER NOT NULL,
    provider_model_name    TEXT NOT NULL DEFAULT '',
    provider_task_id       TEXT NOT NULL DEFAULT '',
    destination_version    INTEGER NOT NULL DEFAULT 1,
    status                 TEXT NOT NULL DEFAULT 'pending',
    error_code             TEXT NOT NULL DEFAULT '',
    error_message          TEXT NOT NULL DEFAULT '',
    request_snapshot       TEXT NOT NULL DEFAULT '',
    size                   TEXT NOT NULL DEFAULT '',
    seconds                INTEGER NOT NULL DEFAULT 0,
    result_url             TEXT NOT NULL DEFAULT '',
    cover_url              TEXT NOT NULL DEFAULT '',
    usage_seconds          INTEGER NOT NULL DEFAULT 0,
    usage_ms               INTEGER NULL,
    usage_tokens           INTEGER NULL,
    pricing_snapshot       TEXT NOT NULL DEFAULT '',
    estimated_micros       INTEGER NOT NULL DEFAULT 0,
    billed                 BOOLEAN NOT NULL DEFAULT 0,
    billed_micros          INTEGER NOT NULL DEFAULT 0,
    expires_at             DATETIME NULL,
    last_polled_at         DATETIME NULL,
    upstream_submitted_at  DATETIME NOT NULL,
    upstream_completed_at  DATETIME NULL,
    created_at             DATETIME NOT NULL,
    updated_at             DATETIME NOT NULL,
    request_id             TEXT NOT NULL DEFAULT '',
    source                 TEXT NOT NULL DEFAULT 'relay',
    served_model           TEXT NULL,
    provider_key_id        TEXT NULL
);

INSERT INTO video_tasks_rebuilt (
    id, api_key_id, model_id, model_name, candidate_id, provider_id,
    provider_model_name, provider_task_id, destination_version, status,
    error_code, error_message, request_snapshot, size, seconds, result_url,
    cover_url, usage_seconds, usage_ms, usage_tokens, pricing_snapshot,
    estimated_micros, billed, billed_micros, expires_at, last_polled_at,
    upstream_submitted_at, upstream_completed_at, created_at, updated_at,
    request_id
)
SELECT
    id, api_key_id, model_id, model_name, candidate_id, provider_id,
    provider_model_name, provider_task_id, destination_version, status,
    error_code, error_message, request_snapshot, size, seconds, result_url,
    cover_url, usage_seconds, usage_ms, usage_tokens, pricing_snapshot,
    estimated_micros, billed, billed_micros, expires_at, last_polled_at,
    upstream_submitted_at, upstream_completed_at, created_at, updated_at,
    request_id
FROM video_tasks;

DROP TABLE video_tasks;
ALTER TABLE video_tasks_rebuilt RENAME TO video_tasks;

CREATE INDEX idx_video_tasks_api_key_id ON video_tasks(api_key_id);
CREATE INDEX idx_video_tasks_status ON video_tasks(status);
CREATE INDEX idx_video_tasks_expires_at ON video_tasks(expires_at);
CREATE INDEX idx_video_tasks_provider_id ON video_tasks(provider_id);
CREATE INDEX idx_video_tasks_request_id ON video_tasks(request_id);

-- +goose Down
-- Restores the NOT NULL the same way it was dropped, by rebuilding in
-- reverse. The copy fails while any probe row exists — deliberate, the
-- same stance the postgres twin takes: a downgrade is only defined for
-- databases where no probe row ever landed, because the old schema cannot
-- represent a task that belongs to no key.
CREATE TABLE video_tasks_original (
    id                     TEXT PRIMARY KEY,
    api_key_id             INTEGER NOT NULL,
    model_id               INTEGER NOT NULL,
    model_name             TEXT NOT NULL DEFAULT '',
    candidate_id           INTEGER NOT NULL,
    provider_id            INTEGER NOT NULL,
    provider_model_name    TEXT NOT NULL DEFAULT '',
    provider_task_id       TEXT NOT NULL DEFAULT '',
    destination_version    INTEGER NOT NULL DEFAULT 1,
    status                 TEXT NOT NULL DEFAULT 'pending',
    error_code             TEXT NOT NULL DEFAULT '',
    error_message          TEXT NOT NULL DEFAULT '',
    request_snapshot       TEXT NOT NULL DEFAULT '',
    size                   TEXT NOT NULL DEFAULT '',
    seconds                INTEGER NOT NULL DEFAULT 0,
    result_url             TEXT NOT NULL DEFAULT '',
    cover_url              TEXT NOT NULL DEFAULT '',
    usage_seconds          INTEGER NOT NULL DEFAULT 0,
    usage_ms               INTEGER NULL,
    usage_tokens           INTEGER NULL,
    pricing_snapshot       TEXT NOT NULL DEFAULT '',
    estimated_micros       INTEGER NOT NULL DEFAULT 0,
    billed                 BOOLEAN NOT NULL DEFAULT 0,
    billed_micros          INTEGER NOT NULL DEFAULT 0,
    expires_at             DATETIME NULL,
    last_polled_at         DATETIME NULL,
    upstream_submitted_at  DATETIME NOT NULL,
    upstream_completed_at  DATETIME NULL,
    created_at             DATETIME NOT NULL,
    updated_at             DATETIME NOT NULL,
    request_id             TEXT NOT NULL DEFAULT ''
);

INSERT INTO video_tasks_original (
    id, api_key_id, model_id, model_name, candidate_id, provider_id,
    provider_model_name, provider_task_id, destination_version, status,
    error_code, error_message, request_snapshot, size, seconds, result_url,
    cover_url, usage_seconds, usage_ms, usage_tokens, pricing_snapshot,
    estimated_micros, billed, billed_micros, expires_at, last_polled_at,
    upstream_submitted_at, upstream_completed_at, created_at, updated_at,
    request_id
)
SELECT
    id, api_key_id, model_id, model_name, candidate_id, provider_id,
    provider_model_name, provider_task_id, destination_version, status,
    error_code, error_message, request_snapshot, size, seconds, result_url,
    cover_url, usage_seconds, usage_ms, usage_tokens, pricing_snapshot,
    estimated_micros, billed, billed_micros, expires_at, last_polled_at,
    upstream_submitted_at, upstream_completed_at, created_at, updated_at,
    request_id
FROM video_tasks;

DROP TABLE video_tasks;
ALTER TABLE video_tasks_original RENAME TO video_tasks;

CREATE INDEX idx_video_tasks_api_key_id ON video_tasks(api_key_id);
CREATE INDEX idx_video_tasks_status ON video_tasks(status);
CREATE INDEX idx_video_tasks_expires_at ON video_tasks(expires_at);
CREATE INDEX idx_video_tasks_provider_id ON video_tasks(provider_id);
CREATE INDEX idx_video_tasks_request_id ON video_tasks(request_id);
