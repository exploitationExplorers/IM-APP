-- Signed two-party MLS transcript agreement. The server stores public signatures only.
CREATE TABLE IF NOT EXISTS e2ee_conversation_policies (
    user_low                 uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_high                uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    transcript_hash          bytea NOT NULL CHECK (octet_length(transcript_hash) = 32),
    policy_revision          bigint NOT NULL CHECK (policy_revision > 0),
    low_device_id            uuid NOT NULL,
    high_device_id           uuid NOT NULL,
    low_directory_revision   bigint NOT NULL CHECK (low_directory_revision >= 0),
    high_directory_revision  bigint NOT NULL CHECK (high_directory_revision >= 0),
    low_signature            bytea NOT NULL CHECK (octet_length(low_signature) = 64),
    high_signature           bytea NOT NULL CHECK (octet_length(high_signature) = 64),
    proposal_id              uuid NOT NULL,
    updated_at               timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_low, user_high),
    CHECK (user_low < user_high)
);

CREATE TABLE IF NOT EXISTS e2ee_conversation_proposals (
    id                       uuid PRIMARY KEY,
    user_low                 uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_high                uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    transcript_hash          bytea NOT NULL CHECK (octet_length(transcript_hash) = 32),
    policy_revision          bigint NOT NULL CHECK (policy_revision > 0),
    low_directory_revision   bigint NOT NULL CHECK (low_directory_revision >= 0),
    high_directory_revision  bigint NOT NULL CHECK (high_directory_revision >= 0),
    expires_at               timestamptz NOT NULL,
    status                   text NOT NULL CHECK (status IN ('pending', 'active', 'expired')),
    low_device_id            uuid,
    high_device_id           uuid,
    low_signature            bytea CHECK (low_signature IS NULL OR octet_length(low_signature) = 64),
    high_signature           bytea CHECK (high_signature IS NULL OR octet_length(high_signature) = 64),
    created_at               timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (user_low < user_high),
    CHECK ((low_device_id IS NULL) = (low_signature IS NULL)),
    CHECK ((high_device_id IS NULL) = (high_signature IS NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS e2ee_conversation_one_pending_proposal
    ON e2ee_conversation_proposals (user_low, user_high) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS e2ee_conversation_proposals_expiry
    ON e2ee_conversation_proposals (expires_at) WHERE status = 'pending';
