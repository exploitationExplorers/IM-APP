-- Additive schema for the device directory pilot. No writes to existing tables.
CREATE TABLE IF NOT EXISTS e2ee_devices (
    user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id     uuid NOT NULL,
    public_key    bytea NOT NULL CHECK (octet_length(public_key) = 65),
    status        text NOT NULL CHECK (status IN ('pending', 'active', 'revoked')),
    PRIMARY KEY (user_id, device_id),
    UNIQUE (user_id, public_key)
);

CREATE TABLE IF NOT EXISTS e2ee_device_events (
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    revision        bigint NOT NULL CHECK (revision > 0),
    signed_intent   bytea NOT NULL,
    signature       bytea NOT NULL CHECK (octet_length(signature) = 64),
    occurred_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, revision)
);
