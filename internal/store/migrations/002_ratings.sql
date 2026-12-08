-- Самооценки самочувствия пользователей (0-100).
-- Одна оценка на пользователя в день: повторная оценка за тот же день
-- перезаписывает предыдущую (ON CONFLICT DO UPDATE).
CREATE TABLE IF NOT EXISTS ratings (
    id        BIGSERIAL PRIMARY KEY,
    user_id   BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    value     INT NOT NULL CHECK (value BETWEEN 0 AND 100),
    note      TEXT NOT NULL DEFAULT '',
    rated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    rated_on  DATE NOT NULL,
    UNIQUE (user_id, rated_on)
);

CREATE INDEX IF NOT EXISTS idx_ratings_user_time ON ratings (user_id, rated_at DESC);
