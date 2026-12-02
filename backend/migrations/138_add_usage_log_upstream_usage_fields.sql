-- Generic upstream-native usage metrics for usage log rows.
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS upstream_usage_quantity NUMERIC(20,10);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS upstream_usage_unit VARCHAR(64);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS upstream_usage_usd_per_unit NUMERIC(20,10);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS upstream_usage_source VARCHAR(64);

COMMENT ON COLUMN usage_logs.upstream_usage_quantity IS 'Provider-native upstream usage quantity, e.g. Kiro credit count.';
COMMENT ON COLUMN usage_logs.upstream_usage_unit IS 'Provider-native upstream usage unit, e.g. kiro_credit.';
COMMENT ON COLUMN usage_logs.upstream_usage_usd_per_unit IS 'USD conversion rate per one upstream usage unit.';
COMMENT ON COLUMN usage_logs.upstream_usage_source IS 'Source of upstream usage metric, e.g. metering_event or usage_limits_delta.';
