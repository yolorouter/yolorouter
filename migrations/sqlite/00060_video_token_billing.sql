-- migrations/sqlite/00060_video_token_billing.sql
--
-- SQLite mirror of migrations/postgres/00060_video_token_billing.sql
-- (INTEGER stands in for the twin's BIGINT; the payloads are the same).
-- See the postgres twin's header note for the full column contract.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN usage_ms INTEGER NULL;
ALTER TABLE video_tasks ADD COLUMN usage_tokens INTEGER NULL;
ALTER TABLE video_tasks ADD COLUMN pricing_snapshot TEXT NOT NULL DEFAULT '';
ALTER TABLE request_logs ADD COLUMN usage_ms INTEGER NULL;
ALTER TABLE request_logs ADD COLUMN video_pricing_snapshot TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE request_logs DROP COLUMN video_pricing_snapshot;
ALTER TABLE request_logs DROP COLUMN usage_ms;
ALTER TABLE video_tasks DROP COLUMN pricing_snapshot;
ALTER TABLE video_tasks DROP COLUMN usage_tokens;
ALTER TABLE video_tasks DROP COLUMN usage_ms;
