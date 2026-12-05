-- migrations/postgres/00060_video_token_billing.sql
--
-- The observation and pricing columns the tier-aware video billing needs:
--
--   usage_ms   the duration a completed video job actually ran, in
--              milliseconds, as the upstream reported it (nullable: rows
--              that completed before the column, and rows whose upstream
--              never reported a duration, stay NULL — meaning "duration
--              unobserved", not zero).
--   usage_tokens the token count a per-million-tokens video job consumed
--              (nullable for the same reason; per-second rows keep NULL).
--   pricing_snapshot on video_tasks / video_pricing_snapshot on
--              request_logs: the {billing_mode, resolution, unit_price}
--              JSON the task was priced with at submit time, written once
--              and read by settlement so a re-computation anywhere, any
--              time, reaches the same number. Empty on unpriced and
--              pre-column rows — empty is "priced by the legacy seconds ×
--              rate formula", never a zero unit price.
--
-- NULLable usage and NOT NULL DEFAULT '' snapshots keep every existing
-- row valid without a backfill: pre-column rows read as unobserved /
-- legacy-formula and settle exactly as they always did. Column semantics
-- are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN usage_ms BIGINT NULL;
ALTER TABLE video_tasks ADD COLUMN usage_tokens BIGINT NULL;
ALTER TABLE video_tasks ADD COLUMN pricing_snapshot TEXT NOT NULL DEFAULT '';
ALTER TABLE request_logs ADD COLUMN usage_ms BIGINT NULL;
ALTER TABLE request_logs ADD COLUMN video_pricing_snapshot TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE request_logs DROP COLUMN IF EXISTS video_pricing_snapshot;
ALTER TABLE request_logs DROP COLUMN IF EXISTS usage_ms;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS pricing_snapshot;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS usage_tokens;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS usage_ms;
