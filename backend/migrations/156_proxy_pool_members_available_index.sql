CREATE INDEX IF NOT EXISTS proxy_pool_members_available_idx
    ON proxy_pool_members (proxy_id, status, enabled, sort_order, id)
    WHERE deleted_at IS NULL;
