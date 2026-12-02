-- Excel has an independent shadow identity; shared configuration is read at runtime.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS upstream_protocol VARCHAR(32) NOT NULL DEFAULT 'default';

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_accounts_upstream_protocol' AND conrelid = 'accounts'::regclass) THEN
        ALTER TABLE accounts ADD CONSTRAINT chk_accounts_upstream_protocol
            CHECK (upstream_protocol IN ('default', 'excel')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_accounts_protocol_requires_parent' AND conrelid = 'accounts'::regclass) THEN
        ALTER TABLE accounts ADD CONSTRAINT chk_accounts_protocol_requires_parent
            CHECK (upstream_protocol = 'default' OR parent_account_id IS NOT NULL) NOT VALID;
    END IF;
END $$;

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS chk_accounts_parent_dimension;
ALTER TABLE accounts ADD CONSTRAINT chk_accounts_parent_dimension
    CHECK (
        (parent_account_id IS NULL AND quota_dimension = 'global' AND upstream_protocol = 'default')
        OR (parent_account_id IS NOT NULL AND quota_dimension <> 'global' AND upstream_protocol = 'default')
        OR (parent_account_id IS NOT NULL AND quota_dimension = 'global' AND upstream_protocol = 'excel')
    ) NOT VALID;

ALTER TABLE accounts VALIDATE CONSTRAINT chk_accounts_upstream_protocol;
ALTER TABLE accounts VALIDATE CONSTRAINT chk_accounts_protocol_requires_parent;
ALTER TABLE accounts VALIDATE CONSTRAINT chk_accounts_parent_dimension;
