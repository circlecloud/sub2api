-- Spark and Excel shadows have independent uniqueness constraints.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_accounts_excel_shadow_per_parent
    ON accounts (parent_account_id)
    WHERE parent_account_id IS NOT NULL
      AND upstream_protocol = 'excel'
      AND deleted_at IS NULL;
