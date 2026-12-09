-- migrations/postgres/00065_video_remixed_from.sql
--
-- The extension lineage column. POST /v1/videos/{id}/extensions continues
-- one completed job's film with a new segment; the task row the extension
-- submits names the job it continues, so the caller can read the chain
-- off the wire's remixed_from_video_id and the operator can reconcile an
-- extension's bill against the film it started from.
--
--   remixed_from_video_id  the source task's own id; NULL on every task
--                          born from its own submit — the column's
--                          "no lineage" state, never an empty string.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN remixed_from_video_id TEXT NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN IF EXISTS remixed_from_video_id;
