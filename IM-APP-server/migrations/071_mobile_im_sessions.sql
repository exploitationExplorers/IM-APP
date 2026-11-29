-- The SDK platform is recorded at IM bootstrap, independent of browser UA.
ALTER TABLE auth_sessions ADD COLUMN IF NOT EXISTS im_mobile_platform SMALLINT CHECK (im_mobile_platform IN (1, 2));
ALTER TABLE auth_sessions ADD COLUMN IF NOT EXISTS im_mobile_token_epoch UUID;
CREATE INDEX IF NOT EXISTS idx_auth_sessions_mobile_im_owner
    ON auth_sessions (user_id, created_at DESC, id DESC) WHERE im_mobile_platform IS NOT NULL;
