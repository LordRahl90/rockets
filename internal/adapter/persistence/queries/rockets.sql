-- name: SetLockTimeout :exec
SELECT set_config('lock_timeout', sqlc.arg(timeout)::text, true);

-- name: EnsureRocket :exec
INSERT INTO rockets (channel) VALUES ($1) ON CONFLICT (channel) DO NOTHING;

-- name: GetRocketForUpdate :one
SELECT * FROM rockets WHERE channel = $1 FOR UPDATE;

-- name: SaveRocket :exec
UPDATE rockets
SET status = $2,
    type = $3,
    speed = $4,
    mission = $5,
    explosion_reason = $6,
    launched_at = $7,
    updated_at = $8,
    last_applied = $9,
    pending = $10
WHERE channel = $1;

-- name: GetLaunchedRocket :one
SELECT * FROM rockets WHERE channel = $1 AND status <> 'AWAITING_LAUNCH';

-- name: ListLaunchedRockets :many
SELECT * FROM rockets
WHERE status <> 'AWAITING_LAUNCH'
ORDER BY
    CASE WHEN sqlc.arg(sort)::text = 'channel'    AND sqlc.arg(dir)::text = 'asc'  THEN channel     END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'channel'    AND sqlc.arg(dir)::text = 'desc' THEN channel     END DESC,
    CASE WHEN sqlc.arg(sort)::text = 'type'       AND sqlc.arg(dir)::text = 'asc'  THEN type        END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'type'       AND sqlc.arg(dir)::text = 'desc' THEN type        END DESC,
    CASE WHEN sqlc.arg(sort)::text = 'speed'      AND sqlc.arg(dir)::text = 'asc'  THEN speed       END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'speed'      AND sqlc.arg(dir)::text = 'desc' THEN speed       END DESC,
    CASE WHEN sqlc.arg(sort)::text = 'mission'    AND sqlc.arg(dir)::text = 'asc'  THEN mission     END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'mission'    AND sqlc.arg(dir)::text = 'desc' THEN mission     END DESC,
    CASE WHEN sqlc.arg(sort)::text = 'status'     AND sqlc.arg(dir)::text = 'asc'  THEN status      END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'status'     AND sqlc.arg(dir)::text = 'desc' THEN status      END DESC,
    CASE WHEN sqlc.arg(sort)::text = 'launchedAt' AND sqlc.arg(dir)::text = 'asc'  THEN launched_at END ASC,
    CASE WHEN sqlc.arg(sort)::text = 'launchedAt' AND sqlc.arg(dir)::text = 'desc' THEN launched_at END DESC,
    channel ASC;
