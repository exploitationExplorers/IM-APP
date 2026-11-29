CREATE TABLE IF NOT EXISTS im_mobile_delivery (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id VARCHAR(128) NOT NULL,
    received INT8MULTIRANGE NOT NULL,
    PRIMARY KEY (user_id, conversation_id)
);
