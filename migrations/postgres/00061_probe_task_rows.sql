-- migrations/postgres/00061_probe_task_rows.sql
--
-- The video task domain grows a third kind of row: the probe-originated
-- task. Background probes (key verification's video arm, the mapping
-- probes) submit a real render the vendor bills for, so the submit now
-- lands as a video_tasks row the same way a routed caller's submit does —
-- the row is the billing evidence the vendor bill can be reconciled
-- against.
--
--   source            where the task came from: 'relay' is a routed
--                     caller request (what every row was before this
--                     column, and what every existing row reads as after
--                     it — the default backfills nothing else), 'probe'
--                     is a submit the gateway itself made.
--   served_model      the upstream's own account of the model that
--                     actually rendered the task, when its answer names
--                     one. Nullable; no writer or reader yet — the column
--                     lands now so the row's shape is stable for the
--                     pricing change that will read it.
--   provider_key_id   the provider credential a probe submitted with,
--                     recorded as its display suffix (the same last-four
--                     derivation provider_keys.key_suffix carries — a
--                     probe may run before the credential is stored, and
--                     the tail is what an operator reconciles a vendor
--                     bill against). Nullable; relay rows carry '' for
--                     now.
--
-- api_key_id drops its NOT NULL: a probe belongs to no key — it enters no
-- key's budget, and every key-scoped read (ownership filter, in-flight
-- reservation sum, poll claim) matches on api_key_id = ?, which a NULL can
-- never satisfy, so probe rows are invisible to callers by construction.
-- Relay rows keep their key exactly as before.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN source TEXT NOT NULL DEFAULT 'relay';
ALTER TABLE video_tasks ADD COLUMN served_model TEXT NULL;
ALTER TABLE video_tasks ADD COLUMN provider_key_id TEXT NULL;
ALTER TABLE video_tasks ALTER COLUMN api_key_id DROP NOT NULL;

-- +goose Down
-- Restores the NOT NULL the same way it was dropped. The SET NOT NULL
-- fails while any probe row exists — deliberate, the same stance the
-- rebuild twins take: a downgrade is only defined for databases where no
-- probe row ever landed, because the old schema cannot represent a task
-- that belongs to no key.
ALTER TABLE video_tasks ALTER COLUMN api_key_id SET NOT NULL;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS provider_key_id;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS served_model;
ALTER TABLE video_tasks DROP COLUMN IF EXISTS source;
