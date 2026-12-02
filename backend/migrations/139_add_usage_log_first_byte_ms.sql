ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS first_byte_ms INTEGER;
ALTER TABLE ops_error_logs ADD COLUMN IF NOT EXISTS first_byte_latency_ms BIGINT;
