-- name: CreatePointEvent :exec
INSERT INTO point_events (tenant_id, client_id, delta, source, member_id)
VALUES ($1, $2, $3, $4, $5);

-- name: HasRecentAccrual :one
SELECT EXISTS (
    SELECT 1
    FROM point_events
    WHERE client_id = $1 AND delta > 0 AND created_at > $2
);

-- name: ListPointEvents :many
SELECT *
FROM point_events
WHERE tenant_id = $1 AND client_id = $2
ORDER BY created_at DESC, id DESC
LIMIT $3;
