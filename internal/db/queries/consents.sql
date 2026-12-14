-- name: UpsertOwnerConsent :exec
INSERT INTO owner_consents (tg_id, accepted_at, offer_version)
VALUES ($1, now(), $2)
ON CONFLICT (tg_id) DO UPDATE
SET accepted_at    = now(),
    offer_version = EXCLUDED.offer_version;
