-- name: ListPendingMessages :many
SELECT payload FROM rocket_messages
WHERE channel = $1 AND state = 'pending'
ORDER BY message_number;

-- name: InsertPendingMessage :exec
INSERT INTO rocket_messages (channel, message_number, message_type, message_time, payload, state)
VALUES ($1, $2, $3, $4, $5, 'pending')
ON CONFLICT (channel, message_number) DO NOTHING;

-- name: MarkMessageProcessed :exec
INSERT INTO rocket_messages (channel, message_number, message_type, message_time, payload, state, processed_at)
VALUES ($1, $2, $3, $4, $5, $6, now())
ON CONFLICT (channel, message_number) DO UPDATE
SET state = EXCLUDED.state,
    processed_at = EXCLUDED.processed_at;

-- name: ListRocketMessages :many
SELECT * FROM rocket_messages
WHERE channel = sqlc.arg(channel)
ORDER BY message_number
LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);

-- name: CountRocketMessages :one
SELECT count(*) FROM rocket_messages
WHERE channel = $1;
