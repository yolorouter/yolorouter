-- migrations/postgres/00062_served_model_pricing.sql
--
-- The served-model pricing annotation. usage.served_model names the model
-- that actually rendered a task (the vendor downgrades a busy prime tier
-- to the standard one and bills accordingly), and the settlement re-prices
-- such a row from the served model's own price table when one exists.
-- The annotation rides beside it:
--
--   served_model_priced  TRUE means the row's settlement used the served
--                        model's own price at the row's tier. FALSE beside
--                        a non-NULL served_model means the downgrade was
--                        recorded but the served model priced nothing this
--                        row could use (no candidate, no tier, a different
--                        billing mode) and the submit-time snapshot
--                        price stood in — the fallback never blocks the
--                        settlement. FALSE beside a NULL served_model is
--                        the every-row default and carries no meaning:
--                        there was no downgrade to price.
--
-- The submit-time pricing_snapshot stays frozen either way — the wall that
-- keeps a later price edit from re-pricing an in-flight task — and the
-- annotation records what the settlement actually decided by.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN served_model_priced BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN IF EXISTS served_model_priced;
