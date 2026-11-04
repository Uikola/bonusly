-- +goose Up
CREATE TABLE tenants (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    is_master       BOOLEAN NOT NULL DEFAULT FALSE,
    bot_id          BIGINT NOT NULL,
    username        TEXT NOT NULL,
    title           TEXT NOT NULL,
    token_encrypted BYTEA NOT NULL,
    webhook_path    TEXT NOT NULL UNIQUE,
    status          TEXT NOT NULL DEFAULT 'trial', -- trial | active | suspended
    trial_ends_at   TIMESTAMPTZ NOT NULL,
    paid_until      TIMESTAMPTZ,
    client_ui_mode  TEXT NOT NULL DEFAULT 'chat',  -- chat | miniapp (miniapp: Phase 2)
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE members (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    tg_id      BIGINT NOT NULL,
    role       TEXT NOT NULL, -- owner | admin
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, tg_id)
);

CREATE TABLE clients (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    tg_id      BIGINT NOT NULL,
    username   TEXT,
    card_code  TEXT NOT NULL UNIQUE,
    points     INTEGER NOT NULL DEFAULT 0 CHECK (points >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, tg_id)
);

CREATE TABLE rewards (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    title       TEXT NOT NULL,
    cost_points INTEGER NOT NULL CHECK (cost_points > 0),
    photo_path  TEXT,
    active      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE point_events (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    client_id  BIGINT NOT NULL REFERENCES clients (id) ON DELETE CASCADE,
    delta      INTEGER NOT NULL,
    source     TEXT NOT NULL, -- scan | manual | system
    member_id  BIGINT REFERENCES members (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE redemptions (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    client_id   BIGINT NOT NULL REFERENCES clients (id) ON DELETE CASCADE,
    reward_id   BIGINT NOT NULL REFERENCES rewards (id) ON DELETE RESTRICT,
    code_secret TEXT NOT NULL UNIQUE,
    status      TEXT NOT NULL DEFAULT 'issued', -- issued | redeemed | cancelled
    issued_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    redeemed_at TIMESTAMPTZ
);

CREATE TABLE campaigns (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    status     TEXT NOT NULL DEFAULT 'draft', -- draft | scheduled | sent
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE onboarding_states (
    chat_id    BIGINT PRIMARY KEY,
    step       TEXT NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_clients_tenant ON clients (tenant_id);
CREATE INDEX idx_rewards_tenant_active ON rewards (tenant_id) WHERE active;
CREATE INDEX idx_point_events_client ON point_events (client_id);
CREATE INDEX idx_point_events_tenant_created ON point_events (tenant_id, created_at);
CREATE INDEX idx_redemptions_tenant_status ON redemptions (tenant_id, status);

-- +goose Down
DROP TABLE IF EXISTS campaigns;
DROP TABLE IF EXISTS onboarding_states;
DROP TABLE IF EXISTS redemptions;
DROP TABLE IF EXISTS point_events;
DROP TABLE IF EXISTS rewards;
DROP TABLE IF EXISTS clients;
DROP TABLE IF EXISTS members;
DROP TABLE IF EXISTS tenants;
