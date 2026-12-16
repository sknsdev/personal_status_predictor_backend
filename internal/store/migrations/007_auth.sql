-- 007_auth: email/password + OAuth (Yandex ID, VK ID, Google).
-- Пользователь без локации допустим: latitude/longitude становятся nullable.
ALTER TABLE users ALTER COLUMN latitude DROP NOT NULL;
ALTER TABLE users ALTER COLUMN longitude DROP NOT NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS email TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_hash TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users (email) WHERE email IS NOT NULL;

CREATE TABLE IF NOT EXISTS user_oauth (
    provider         TEXT NOT NULL,
    provider_user_id TEXT NOT NULL,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email            TEXT,
    linked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_user_id)
);
CREATE INDEX IF NOT EXISTS idx_user_oauth_user ON user_oauth (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_oauth_user_provider ON user_oauth (user_id, provider);

CREATE TABLE IF NOT EXISTS oauth_flows (
    state            TEXT PRIMARY KEY,
    poll_token_hash  TEXT NOT NULL UNIQUE,
    provider         TEXT NOT NULL,
    mode             TEXT NOT NULL DEFAULT 'login',      -- login | link
    link_user_id     BIGINT REFERENCES users(id) ON DELETE CASCADE,
    locale           TEXT NOT NULL DEFAULT 'en',
    code_verifier    TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'pending',   -- pending | authorized | error
    result_user_id   BIGINT REFERENCES users(id) ON DELETE CASCADE,
    error_code       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at       TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oauth_flows_expires ON oauth_flows (expires_at);
