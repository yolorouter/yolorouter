-- migrations/sqlite/00064_video_callback_url.sql
--
-- SQLite mirror of migrations/postgres/00064_video_callback_url.sql
-- (the payloads are the same).
-- A plain ADD COLUMN needs no table rebuild — existing rows read NULL,
-- which is the column's own "no callback endpoint was asked for" state.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN callback_url TEXT NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN callback_url;
