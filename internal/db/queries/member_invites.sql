-- name: UpsertMemberInvite :one
INSERT INTO member_invites (tenant_id, tg_id, code, expires_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (tenant_id, tg_id) DO UPDATE
SET code       = EXCLUDED.code,
    expires_at = EXCLUDED.expires_at,
    used_at    = NULL
RETURNING *;

-- name: LockMemberInvite :one
SELECT *
FROM member_invites
WHERE tenant_id = $1 AND code = $2
FOR UPDATE;

-- name: MarkMemberInviteUsed :exec
UPDATE member_invites
SET used_at = now()
WHERE id = $1;
