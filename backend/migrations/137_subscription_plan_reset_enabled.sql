-- Allow subscription plans to be enabled/disabled for user quota reset.
ALTER TABLE subscription_plans
    ADD COLUMN IF NOT EXISTS reset_enabled BOOLEAN;

-- Preserve historical sale visibility: existing on-sale plans remain resettable,
-- while previously delisted plans default to non-resettable. Restrict to NULL so
-- reruns do not overwrite administrator edits after the column exists.
UPDATE subscription_plans
SET reset_enabled = for_sale
WHERE reset_enabled IS NULL;

ALTER TABLE subscription_plans
    ALTER COLUMN reset_enabled SET DEFAULT TRUE,
    ALTER COLUMN reset_enabled SET NOT NULL;

CREATE INDEX IF NOT EXISTS subscriptionplan_group_id_reset_enabled
    ON subscription_plans (group_id, reset_enabled);
