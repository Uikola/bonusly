-- name: CreateTenant :one
INSERT INTO tenants (
    is_master, bot_id, username, title, token_encrypted,
    webhook_path, status, trial_ends_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8
)
RETURNING *;

-- name: GetTenantByWebhookPath :one
SELECT *
FROM tenants
WHERE webhook_path = $1;

-- name: GetTenantByBotID :one
SELECT *
FROM tenants
WHERE bot_id = $1;

-- name: UpdateTenantTitle :exec
UPDATE tenants
SET title = $2
WHERE id = $1;
