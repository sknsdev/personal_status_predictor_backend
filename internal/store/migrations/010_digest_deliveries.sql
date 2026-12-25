CREATE TABLE IF NOT EXISTS digest_deliveries (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    local_day DATE NOT NULL,
    attempts INTEGER NOT NULL,
    retry_at TIMESTAMPTZ NOT NULL,
    sent_at TIMESTAMPTZ,
    PRIMARY KEY (user_id, local_day)
);

INSERT INTO digest_deliveries (user_id, local_day, attempts, retry_at, sent_at)
SELECT id, last_digest_on, 1, COALESCE(last_digest_at, now()), COALESCE(last_digest_at, now())
FROM users WHERE last_digest_on IS NOT NULL
ON CONFLICT (user_id, local_day) DO NOTHING;
