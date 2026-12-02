-- Add subscription concurrency configuration to groups.
ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS subscription_concurrency INTEGER NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'groups_subscription_concurrency_non_negative'
          AND conrelid = 'groups'::regclass
    ) THEN
        ALTER TABLE groups
            ADD CONSTRAINT groups_subscription_concurrency_non_negative
            CHECK (subscription_concurrency >= 0)
            NOT VALID;
    END IF;
END $$;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'groups_subscription_concurrency_non_negative'
          AND conrelid = 'groups'::regclass
          AND NOT convalidated
    ) THEN
        ALTER TABLE groups
            VALIDATE CONSTRAINT groups_subscription_concurrency_non_negative;
    END IF;
END $$;

-- Backfill existing active subscription holders to the immediate concurrency
-- semantics introduced by subscription_concurrency. Only users with at least
-- one currently active subscription are touched. When all active subscription
-- groups have subscription_concurrency <= 0, fall back to settings.default_concurrency;
-- missing/invalid settings fall back to the application default of 5.
WITH default_setting AS (
    SELECT COALESCE(
        MAX(
            CASE
                WHEN value ~ '^[0-9]+$'
                    AND length(value) <= 10
                    AND value::bigint BETWEEN 1 AND 2147483647
                    THEN value::integer
                ELSE NULL
            END
        ),
        5
    ) AS default_concurrency
    FROM settings
    WHERE key = 'default_concurrency'
), active_subscription_concurrency AS (
    SELECT
        us.user_id,
        MAX(COALESCE(g.subscription_concurrency, 0)) AS max_subscription_concurrency
    FROM user_subscriptions us
    JOIN groups g ON g.id = us.group_id AND g.deleted_at IS NULL
    WHERE us.status = 'active'
      AND us.expires_at > NOW()
      AND us.deleted_at IS NULL
    GROUP BY us.user_id
), target_concurrency AS (
    SELECT
        asc_users.user_id,
        CASE
            WHEN asc_users.max_subscription_concurrency > 0 THEN asc_users.max_subscription_concurrency
            ELSE ds.default_concurrency
        END AS concurrency
    FROM active_subscription_concurrency asc_users
    CROSS JOIN default_setting ds
)
UPDATE users u
SET concurrency = target_concurrency.concurrency
FROM target_concurrency
WHERE u.id = target_concurrency.user_id
  AND u.concurrency IS DISTINCT FROM target_concurrency.concurrency;
