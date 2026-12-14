-- +goose Up
ALTER TABLE tenants
    ADD COLUMN trial_reminder_sent_at TIMESTAMPTZ,
    ADD COLUMN suspended_at           TIMESTAMPTZ,
    ADD COLUMN payment_notified_at    TIMESTAMPTZ;

-- +goose Down
ALTER TABLE tenants
    DROP COLUMN IF EXISTS trial_reminder_sent_at,
    DROP COLUMN IF EXISTS suspended_at,
    DROP COLUMN IF EXISTS payment_notified_at;
