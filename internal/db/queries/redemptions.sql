-- name: CreateRedemption :one
INSERT INTO redemptions (tenant_id, client_id, reward_id, code_secret)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetRedemptionByCode :one
SELECT *
FROM redemptions
WHERE tenant_id = $1 AND code_secret = $2;

-- name: RedeemRedemption :one
UPDATE redemptions
SET status = 'redeemed', redeemed_at = now()
WHERE tenant_id = $1 AND code_secret = $2 AND status = 'issued'
RETURNING *;

-- name: ListIssuedRedemptions :many
SELECT *
FROM redemptions
WHERE tenant_id = $1 AND client_id = $2 AND status = 'issued'
ORDER BY issued_at DESC, id DESC;

-- name: CountRedemptionsSince :one
SELECT count(*)
FROM redemptions
WHERE tenant_id = $1 AND status = 'redeemed' AND redeemed_at >= $2;
