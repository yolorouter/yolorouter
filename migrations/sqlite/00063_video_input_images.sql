-- migrations/sqlite/00063_video_input_images.sql
--
-- SQLite mirror of migrations/postgres/00063_video_input_images.sql
-- (INTEGER stands in for the twin's BIGINT; the payloads are the same).
-- A plain ADD COLUMN needs no table rebuild — existing rows read NULL,
-- which is the column's own "no count was reported" state.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN usage_input_images INTEGER NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN usage_input_images;
