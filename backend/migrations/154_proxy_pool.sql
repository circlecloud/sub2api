-- proxies: proxy pool configuration
ALTER TABLE proxies ADD COLUMN IF NOT EXISTS pool_config JSONB NOT NULL DEFAULT '{}'::jsonb;

-- proxy_pool_members: parsed members for protocol=pool proxies
CREATE TABLE IF NOT EXISTS proxy_pool_members (
    id BIGSERIAL PRIMARY KEY,
    proxy_id BIGINT NOT NULL REFERENCES proxies(id) ON DELETE CASCADE,
    raw_url varchar(2000) NOT NULL,
    normalized_url varchar(2000) NOT NULL,
    scheme varchar(20) NOT NULL,
    name varchar(255),
    status varchar(20) NOT NULL DEFAULT 'active',
    enabled boolean NOT NULL DEFAULT true,
    weight integer NOT NULL DEFAULT 1,
    priority integer NOT NULL DEFAULT 0,
    sort_order integer NOT NULL DEFAULT 0,
    latency_ms integer,
    last_error varchar(255),
    last_checked_at timestamptz,
    disabled_until timestamptz,
    success_count BIGINT NOT NULL DEFAULT 0,
    failure_count BIGINT NOT NULL DEFAULT 0,
    consecutive_failures integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT NOW(),
    updated_at timestamptz NOT NULL DEFAULT NOW(),
    deleted_at timestamptz
);

CREATE INDEX IF NOT EXISTS proxy_pool_members_proxy_id_idx ON proxy_pool_members (proxy_id);
CREATE INDEX IF NOT EXISTS proxy_pool_members_proxy_id_status_enabled_idx ON proxy_pool_members (proxy_id, status, enabled);
CREATE INDEX IF NOT EXISTS proxy_pool_members_proxy_id_sort_order_idx ON proxy_pool_members (proxy_id, sort_order);
CREATE INDEX IF NOT EXISTS proxy_pool_members_disabled_until_idx ON proxy_pool_members (disabled_until);
CREATE INDEX IF NOT EXISTS proxy_pool_members_deleted_at_idx ON proxy_pool_members (deleted_at);
CREATE UNIQUE INDEX IF NOT EXISTS proxy_pool_members_proxy_id_normalized_url_idx ON proxy_pool_members (proxy_id, normalized_url);
