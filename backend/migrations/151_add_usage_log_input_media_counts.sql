ALTER TABLE usage_logs
  ADD COLUMN IF NOT EXISTS image_input_count integer NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS file_input_count integer NOT NULL DEFAULT 0;
