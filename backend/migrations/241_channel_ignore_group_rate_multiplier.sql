ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS ignore_group_rate_multiplier BOOLEAN NOT NULL DEFAULT FALSE;
