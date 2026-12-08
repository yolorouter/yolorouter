-- migrations/postgres/00062_served_model_pricing.sql
--
-- The served-model pricing annotation. usage.served_model names the model
-- that actually rendered a task (the vendor downgrades a busy prime tier
-- to the standard one and bills accordingly), and the settlement re-prices
-- such a row from the served model's own price table when one exists. The
-- annotation records the case where it could not:
--
--   served_model_price_fallback  TRUE means the answer named a served
--                        model, but that model priced nothing this row
--                        could use (no candidate on the provider, no price
--                        at the row's tier, a billing mode the snapshot
--                        does not speak) and the submit-time snapshot
--                        price stood in — the fallback never blocks the
--                        settlement. FALSE covers everything else: the
--                        served model's own price decided the settlement,
--                        the answer named the model the submit already
--                        used, or the answer named no model at all (the
--                        every-row default — there was no downgrade to
--                        re-price, and a normal same-name answer is FALSE
--                        exactly like a no-downgrade row).
--
-- The submit-time pricing_snapshot stays frozen either way — the wall that
-- keeps a later price edit from re-pricing an in-flight task — and the
-- annotation says which price the settlement actually decided by.
--
-- Column semantics are shared with the sqlite twin.

-- +goose Up
ALTER TABLE video_tasks ADD COLUMN served_model_price_fallback BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE video_tasks DROP COLUMN IF EXISTS served_model_price_fallback;
