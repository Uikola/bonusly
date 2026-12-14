-- +goose Up
CREATE TABLE member_invites (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    tg_id      BIGINT NOT NULL,
    code       TEXT NOT NULL CHECK (code ~ '^[0-9]{6}$'),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, tg_id)
);

-- +goose Down
DROP TABLE IF EXISTS member_invites;
