ALTER TABLE accounts
    DROP CONSTRAINT IF EXISTS chk_accounts_upstream_protocol,
    DROP CONSTRAINT IF EXISTS chk_accounts_parent_dimension;
