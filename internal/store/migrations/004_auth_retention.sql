-- 004: аутентификация по API-токену, настройки утреннего дайджеста, индекс для retention.
-- Существующие пользователи получают токены автоматически (UUID).

ALTER TABLE users ADD COLUMN IF NOT EXISTS api_token TEXT;
UPDATE users SET api_token = gen_random_uuid()::text WHERE api_token IS NULL;
ALTER TABLE users ALTER COLUMN api_token SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_api_token ON users (api_token);

ALTER TABLE users ADD COLUMN IF NOT EXISTS notify_hour INT CHECK (notify_hour BETWEEN 0 AND 23);
ALTER TABLE users ADD COLUMN IF NOT EXISTS webhook_url TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS last_digest_on DATE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS last_digest_at TIMESTAMPTZ;

-- retention: удаление старых снапшотов по observed_at
CREATE INDEX IF NOT EXISTS idx_observations_time ON observations (observed_at);
