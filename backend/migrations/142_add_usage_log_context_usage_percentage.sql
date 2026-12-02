ALTER TABLE usage_logs
    ADD COLUMN IF NOT EXISTS context_usage_percentage NUMERIC;
