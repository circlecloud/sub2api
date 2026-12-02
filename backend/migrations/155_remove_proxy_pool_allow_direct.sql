-- Remove obsolete proxy-pool direct-member allowance flags from JSONB config.
UPDATE proxies
SET pool_config = COALESCE(pool_config, '{}'::jsonb) - 'pool_allow_direct' - 'allow_direct'
WHERE pool_config ? 'pool_allow_direct' OR pool_config ? 'allow_direct';
