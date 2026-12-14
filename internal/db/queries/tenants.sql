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

-- name: ListTenants :many
SELECT *
FROM tenants
ORDER BY id DESC
LIMIT $1;

-- name: ListTrialsEndingBefore :many
SELECT *
FROM tenants
WHERE status = 'trial' AND trial_ends_at <= $1
ORDER BY id;

-- name: ListOverdueTenants :many
SELECT *
FROM tenants
WHERE (status = 'trial' AND trial_ends_at <= $1)
   OR (status = 'active' AND paid_until IS NOT NULL AND paid_until <= $1)
ORDER BY id;

-- name: SetTenantStatus :exec
UPDATE tenants
SET status = $2, suspended_at = $3
WHERE id = $1;

-- name: SetTrialReminderSent :exec
UPDATE tenants
SET trial_reminder_sent_at = $2
WHERE id = $1;

-- name: SetPaidUntil :exec
UPDATE tenants
SET paid_until = $2, status = $3, suspended_at = NULL, payment_notified_at = NULL
WHERE id = $1;

-- name: SetPaymentNotified :exec
UPDATE tenants
SET payment_notified_at = now()
WHERE id = $1;

-- name: GetOwnerTgID :one
SELECT tg_id
FROM members
WHERE tenant_id = $1 AND role = 'owner'
ORDER BY id
LIMIT 1;

-- name: UpdateTenantTitle :exec
UPDATE tenants
SET title = $2
WHERE id = $1;
