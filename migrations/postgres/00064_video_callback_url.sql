-- migrations/postgres/00064_video_callback_url.sql
--
-- The callback endpoint column. A submit may name an http(s) URL the
-- gateway notifies once, with a signed POST, when the task first lands
-- in a terminal state (completed, failed, cancelled, expired) — one
-- best-effort attempt, never retried, because the job resource the
-- notification carries stays readable at GET /v1/videos/{id} whatever
-- the POST's fate.
--
--   callback_url  the caller's own endpoint, validated at submit time
--                 (scheme http or https, at most 2048 characters);
--                 NULL on every task that submitted without one — probe
--                 rows among them, which never carry one — and NULL is
--                 the column's "no callback was asked for", never an
--                 empty string.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN callback_url TEXT NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN IF EXISTS callback_url;
