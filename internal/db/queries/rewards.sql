-- name: CreateReward :one
INSERT INTO rewards (tenant_id, title, cost_points)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetReward :one
SELECT *
FROM rewards
WHERE tenant_id = $1 AND id = $2;

-- name: ListActiveRewards :many
SELECT *
FROM rewards
WHERE tenant_id = $1 AND active
ORDER BY cost_points, id;

-- name: ListRewards :many
SELECT *
FROM rewards
WHERE tenant_id = $1
ORDER BY active DESC, cost_points, id;

-- name: UpdateReward :one
UPDATE rewards
SET title       = $2,
    cost_points = $3,
    active      = $4
WHERE tenant_id = $1 AND id = $5
RETURNING *;

-- name: SetRewardPhoto :one
UPDATE rewards
SET photo_path = $2
WHERE tenant_id = $1 AND id = $3
RETURNING *;

-- name: CountRewardRedemptions :one
SELECT count(*)
FROM redemptions
WHERE tenant_id = $1 AND reward_id = $2;

-- name: DeleteReward :execrows
DELETE FROM rewards
WHERE tenant_id = $1 AND id = $2;
