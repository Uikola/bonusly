-- name: CreateClient :one
INSERT INTO clients (tenant_id, tg_id, username, card_code)
VALUES ($1, $2, $3, $4)
ON CONFLICT (tenant_id, tg_id) DO UPDATE
SET username = EXCLUDED.username
RETURNING *;

-- name: GetClient :one
SELECT *
FROM clients
WHERE tenant_id = $1 AND id = $2;

-- name: GetClientByTgID :one
SELECT *
FROM clients
WHERE tenant_id = $1 AND tg_id = $2;

-- name: LockClient :one
SELECT *
FROM clients
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: LockClientByCardCode :one
SELECT *
FROM clients
WHERE tenant_id = $1 AND card_code = $2
FOR UPDATE;

-- name: AddClientPoints :one
UPDATE clients
SET points = points + $3
WHERE tenant_id = $1 AND id = $2 AND points + $3 >= 0
RETURNING *;
