-- 134_mail_code_services.sql
-- Mail code provider/mailbox management tables for admin-managed OTP mailbox services.

CREATE TABLE IF NOT EXISTS mail_code_providers (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    type VARCHAR(50) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS mail_code_providers_default_unique_active
    ON mail_code_providers (is_default)
    WHERE deleted_at IS NULL AND is_default;

CREATE INDEX IF NOT EXISTS mail_code_providers_type_idx
    ON mail_code_providers (type);
CREATE INDEX IF NOT EXISTS mail_code_providers_enabled_idx
    ON mail_code_providers (enabled);
CREATE INDEX IF NOT EXISTS mail_code_providers_deleted_at_idx
    ON mail_code_providers (deleted_at);

CREATE TABLE IF NOT EXISTS mail_code_mailboxes (
    id BIGSERIAL PRIMARY KEY,
    provider_id BIGINT NOT NULL REFERENCES mail_code_providers(id) ON DELETE CASCADE,
    email VARCHAR(255) NOT NULL,
    mailbox VARCHAR(255) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    notes TEXT NULL,
    bound_account_id BIGINT NULL REFERENCES accounts(id) ON DELETE SET NULL,
    last_seen_at TIMESTAMPTZ NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS mail_code_mailboxes_provider_email_unique_active
    ON mail_code_mailboxes (provider_id, email)
    WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS mail_code_mailboxes_provider_mailbox_unique_active
    ON mail_code_mailboxes (provider_id, mailbox)
    WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS mail_code_mailboxes_bound_account_unique_active
    ON mail_code_mailboxes (bound_account_id)
    WHERE deleted_at IS NULL AND bound_account_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS mail_code_mailboxes_provider_id_idx
    ON mail_code_mailboxes (provider_id);
CREATE INDEX IF NOT EXISTS mail_code_mailboxes_status_idx
    ON mail_code_mailboxes (status);
CREATE INDEX IF NOT EXISTS mail_code_mailboxes_bound_account_id_idx
    ON mail_code_mailboxes (bound_account_id);
CREATE INDEX IF NOT EXISTS mail_code_mailboxes_deleted_at_idx
    ON mail_code_mailboxes (deleted_at);
