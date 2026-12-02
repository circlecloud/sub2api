-- Keep the database CHECK constraint synchronized with the code platform whitelist.
-- The complete replacement also retains Grok so deployments with existing Grok quota rows remain compatible.
ALTER TABLE user_platform_quotas
    DROP CONSTRAINT IF EXISTS user_platform_quotas_platform_check;

ALTER TABLE user_platform_quotas
    ADD CONSTRAINT user_platform_quotas_platform_check
    CHECK (platform IN ('anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'kiro'));
