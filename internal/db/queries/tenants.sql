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

-- name: GetTenant :one
SELECT *
FROM tenants
WHERE id = $1;

-- name: ListTenantsByOwner :many
SELECT t.*
FROM tenants t
JOIN members m ON m.tenant_id = t.id
WHERE m.tg_id = $1 AND m.role = 'owner'
ORDER BY t.id;

-- name: ListRunningTenants :many
SELECT *
FROM tenants
WHERE status IN ('trial', 'active')
ORDER BY id;

-- name: DeleteTenant :exec
DELETE FROM tenants
WHERE id = $1;

-- name: UpdateTenantTitle :exec
UPDATE tenants
SET title = $2
WHERE id = $1;
