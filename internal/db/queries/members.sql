-- name: CreateMember :exec
INSERT INTO members (tenant_id, tg_id, role, username)
VALUES ($1, $2, $3, $4);

-- name: GetMember :one
SELECT *
FROM members
WHERE tenant_id = $1 AND tg_id = $2;

-- name: GetMemberByID :one
SELECT *
FROM members
WHERE tenant_id = $1 AND id = $2;

-- name: ListMembers :many
SELECT *
FROM members
WHERE tenant_id = $1
ORDER BY created_at, id;

-- name: DeleteMember :execrows
DELETE FROM members
WHERE tenant_id = $1 AND id = $2 AND role <> 'owner';
