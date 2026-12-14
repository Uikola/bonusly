-- +goose Up
CREATE TABLE owner_consents (
    tg_id         BIGINT PRIMARY KEY,
    accepted_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    offer_version TEXT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS owner_consents;
