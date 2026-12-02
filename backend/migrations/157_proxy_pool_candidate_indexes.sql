CREATE INDEX IF NOT EXISTS proxy_pool_members_probe_due_idx
    ON proxy_pool_members (proxy_id, enabled, status, disabled_until, last_checked_at, sort_order, id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS proxy_pool_members_last_checked_idx
    ON proxy_pool_members (proxy_id, last_checked_at, id)
    WHERE deleted_at IS NULL;
