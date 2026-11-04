-- name: CreateMember :exec
INSERT INTO members (tenant_id, tg_id, role)
VALUES ($1, $2, $3);
