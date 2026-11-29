CREATE TABLE IF NOT EXISTS official_announcements (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    body TEXT NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
    published_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    withdrawn_at TIMESTAMPTZ,
    published_by UUID NOT NULL,
    request_key UUID NOT NULL,
    UNIQUE (published_by, request_key)
);

CREATE INDEX IF NOT EXISTS official_announcements_visible_idx ON official_announcements (id DESC)
    WHERE withdrawn_at IS NULL;

CREATE TABLE IF NOT EXISTS official_announcement_reads (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    through_id BIGINT NOT NULL REFERENCES official_announcements(id)
);
