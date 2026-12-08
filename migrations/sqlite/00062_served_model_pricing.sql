-- migrations/sqlite/00062_served_model_pricing.sql
--
-- SQLite mirror of migrations/postgres/00062_served_model_pricing.sql
-- (INTEGER stands in for the twin's BOOLEAN; the payloads are the same).
-- See the postgres twin's header note for the full column contract. A
-- plain ADD COLUMN with a constant default needs no table rebuild — every
-- existing row reads the default, which is the column's whole backfill.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN served_model_price_fallback INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN served_model_price_fallback;
