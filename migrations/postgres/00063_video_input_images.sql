-- migrations/postgres/00063_video_input_images.sql
--
-- The input-picture metering column. The MiniMax H3 family meters its
-- picture input per task and answers its query with the count —
-- input_image_count, first, last, and reference images summed — pricing
-- the pictures past a small free quota per image. The settlement bills
-- that overage from this column, so the completion's own answer is what
-- a later reconciliation pass re-derives the bill from.
--
--   usage_input_images  the count the completion stated; NULL when the
--                      answer named no count, which is every family but
--                      the metering one — NULL is the column's "no input
--                      was reported", never a zero.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN usage_input_images BIGINT NULL;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN IF EXISTS usage_input_images;
