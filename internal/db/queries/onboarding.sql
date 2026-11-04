-- name: UpsertOnboardingState :exec
INSERT INTO onboarding_states (chat_id, step, payload, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (chat_id) DO UPDATE
SET step       = EXCLUDED.step,
    payload    = EXCLUDED.payload,
    updated_at = now();

-- name: GetOnboardingState :one
SELECT *
FROM onboarding_states
WHERE chat_id = $1;

-- name: DeleteOnboardingState :exec
DELETE FROM onboarding_states
WHERE chat_id = $1;
