-- migrations/sqlite/00065_video_remixed_from.sql
--
-- SQLite mirror of migrations/postgres/00065_video_remixed_from.sql
-- (the payloads are the same).
-- A plain ADD COLUMN needs no table rebuild — existing rows read NULL,
-- which is the column's own "this task was born from its own submit"
-- state.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN remixed_from_video_id TEXT NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN remixed_from_video_id;
