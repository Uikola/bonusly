-- name: CreateReward :one
INSERT INTO rewards (tenant_id, title, cost_points)
VALUES ($1, $2, $3)
RETURNING *;
