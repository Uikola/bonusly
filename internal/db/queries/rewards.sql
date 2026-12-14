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
