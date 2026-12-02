ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS extra JSONB NOT NULL DEFAULT '{}'::jsonb;

UPDATE groups
SET extra = jsonb_set(
    COALESCE(extra, '{}'::jsonb),
    '{subscription}',
    CASE
        WHEN jsonb_typeof(extra->'subscription') = 'object' THEN extra->'subscription'
        WHEN COALESCE(extra, '{}'::jsonb) ? 'subscription' THEN jsonb_build_object('_legacy_value', extra->'subscription')
        ELSE '{}'::jsonb
    END
        || CASE
            WHEN jsonb_typeof(extra->'subscription') = 'object'
                 AND (extra->'subscription') ? 'concurrency' THEN '{}'::jsonb
            ELSE jsonb_build_object('concurrency', subscription_concurrency)
           END
        || CASE
            WHEN jsonb_typeof(extra->'subscription') = 'object'
                 AND (extra->'subscription') ? 'reset_type' THEN '{}'::jsonb
            ELSE jsonb_build_object('reset_type', 'request')
           END,
    true
)
WHERE jsonb_typeof(extra->'subscription') IS DISTINCT FROM 'object'
   OR NOT ((extra->'subscription') ? 'concurrency')
   OR NOT ((extra->'subscription') ? 'reset_type');
