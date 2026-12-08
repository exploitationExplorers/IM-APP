-- Public MLS material only. Keep consumed fingerprints so expired uploads cannot be recycled.
CREATE TABLE IF NOT EXISTS e2ee_key_packages (
    package_hash       bytea PRIMARY KEY CHECK (octet_length(package_hash) = 32),
    user_id            uuid NOT NULL,
    device_id          uuid NOT NULL,
    wire_data          bytea NOT NULL CHECK (octet_length(wire_data) BETWEEN 1 AND 8192),
    upload_signature   bytea NOT NULL CHECK (octet_length(upload_signature) = 64),
    expires_at         timestamptz NOT NULL,
    uploaded_at        timestamptz NOT NULL DEFAULT clock_timestamp(),
    claimed_at         timestamptz,
    claimant_user_id   uuid,
    claimant_device_id uuid,
    claim_id           uuid,
    FOREIGN KEY (user_id, device_id) REFERENCES e2ee_devices(user_id, device_id) ON DELETE CASCADE,
    FOREIGN KEY (claimant_user_id, claimant_device_id) REFERENCES e2ee_devices(user_id, device_id) ON DELETE SET NULL,
    UNIQUE (claimant_user_id, claimant_device_id, claim_id),
    CHECK ((claimed_at IS NULL) = (claim_id IS NULL))
);

CREATE INDEX IF NOT EXISTS e2ee_key_packages_owner ON e2ee_key_packages (user_id, device_id, uploaded_at);
CREATE INDEX IF NOT EXISTS e2ee_key_packages_claimant ON e2ee_key_packages (claimant_user_id, claimed_at) WHERE claimed_at IS NOT NULL;
