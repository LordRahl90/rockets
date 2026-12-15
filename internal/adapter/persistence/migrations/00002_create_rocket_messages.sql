-- +goose Up
CREATE TABLE rocket_messages (
    channel        UUID        NOT NULL REFERENCES rockets (channel) ON DELETE CASCADE,
    message_number BIGINT      NOT NULL CHECK (message_number > 0),
    message_type   TEXT        NOT NULL,
    message_time   TIMESTAMPTZ NOT NULL,
    payload        JSONB       NOT NULL,
    state          TEXT        NOT NULL CHECK (state IN ('pending', 'applied', 'ignored')),
    received_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at   TIMESTAMPTZ,
    PRIMARY KEY (channel, message_number),
    CHECK ((state = 'pending') = (processed_at IS NULL))
);

INSERT INTO rocket_messages (channel, message_number, message_type, message_time, payload, state)
SELECT r.channel,
       (m -> 'metadata' ->> 'messageNumber')::BIGINT,
       m -> 'metadata' ->> 'messageType',
       (m -> 'metadata' ->> 'messageTime')::TIMESTAMPTZ,
       m,
       'pending'
FROM rockets r
CROSS JOIN LATERAL jsonb_array_elements(r.pending) AS m;

ALTER TABLE rockets DROP COLUMN pending;

-- +goose Down
ALTER TABLE rockets ADD COLUMN pending JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(pending) = 'array');

UPDATE rockets r
SET pending = p.messages
FROM (
    SELECT channel, jsonb_agg(payload ORDER BY message_number) AS messages
    FROM rocket_messages
    WHERE state = 'pending'
    GROUP BY channel
) p
WHERE p.channel = r.channel;

DROP TABLE rocket_messages;
