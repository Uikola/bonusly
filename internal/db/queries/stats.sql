-- name: CountClients :one
SELECT count(*)
FROM clients
WHERE tenant_id = $1;

-- name: CountVisitsSince :one
SELECT count(*)
FROM point_events
WHERE tenant_id = $1 AND delta > 0 AND created_at >= $2;

-- name: SumClientPoints :one
SELECT COALESCE(sum(points), 0)::bigint
FROM clients
WHERE tenant_id = $1;
