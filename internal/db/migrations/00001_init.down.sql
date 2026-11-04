-- +goose Down
DROP TABLE IF EXISTS campaigns;
DROP TABLE IF EXISTS onboarding_states;
DROP TABLE IF EXISTS redemptions;
DROP TABLE IF EXISTS point_events;
DROP TABLE IF EXISTS rewards;
DROP TABLE IF EXISTS clients;
DROP TABLE IF EXISTS members;
DROP TABLE IF EXISTS tenants;
