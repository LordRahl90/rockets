-- +goose Up
CREATE TABLE rockets (
    channel          UUID        PRIMARY KEY,
    status           TEXT        NOT NULL DEFAULT 'AWAITING_LAUNCH'
                                 CHECK (status IN ('AWAITING_LAUNCH', 'IN_FLIGHT', 'EXPLODED')),
    type             TEXT,
    speed            BIGINT      NOT NULL DEFAULT 0 CHECK (speed >= 0),
    mission          TEXT,
    explosion_reason TEXT,
    launched_at      TIMESTAMPTZ,
    updated_at       TIMESTAMPTZ,
    last_applied     BIGINT      NOT NULL DEFAULT 0 CHECK (last_applied >= 0),
    pending          JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(pending) = 'array')
);

-- +goose Down
DROP TABLE rockets;
