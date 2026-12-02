CREATE TABLE IF NOT EXISTS api_key_group_routes (
    api_key_id BIGINT PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    group_ids JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_api_key_group_routes_group_ids_non_empty
        CHECK (
            CASE
                WHEN jsonb_typeof(group_ids) = 'array'
                THEN jsonb_array_length(group_ids) > 0
                ELSE FALSE
            END
        )
);
CREATE INDEX IF NOT EXISTS idx_api_key_group_routes_group_ids_gin
    ON api_key_group_routes USING GIN (group_ids jsonb_path_ops);
