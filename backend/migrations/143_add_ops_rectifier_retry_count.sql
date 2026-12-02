ALTER TABLE ops_error_logs
  ADD COLUMN IF NOT EXISTS rectifier_retry_count BIGINT NOT NULL DEFAULT 0;

UPDATE ops_error_logs
SET rectifier_retry_count = COALESCE(
  NULLIF(substring(error_body FROM '"rectifier_retry_count"\s*:\s*"?([0-9]+)"?'), '')::bigint,
  NULLIF(substring(error_body FROM 'rectifier_retry_count\s*=\s*([0-9]+)'), '')::bigint,
  0
)
WHERE rectifier_retry_count = 0
  AND COALESCE(error_body, '') <> ''
  AND (
    error_body ~ '"rectifier_retry_count"\s*:\s*"?[0-9]+"?'
    OR error_body ~ 'rectifier_retry_count\s*=\s*[0-9]+'
  );
