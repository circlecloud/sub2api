ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS thinking_tokens INTEGER NOT NULL DEFAULT 0;

COMMENT ON COLUMN usage_logs.thinking_tokens IS 'Display-only token breakdown included in output_tokens; not billed separately.';
