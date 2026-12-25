CREATE TABLE IF NOT EXISTS forecast_archive (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    target_date DATE NOT NULL,
    issued_on DATE NOT NULL,
    issued_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    horizon_days INT NOT NULL,
    algorithm_version TEXT NOT NULL,
    method TEXT NOT NULL,
    predicted DOUBLE PRECISION NOT NULL,
    confidence TEXT NOT NULL DEFAULT '',
    range_low DOUBLE PRECISION NOT NULL DEFAULT 0,
    range_high DOUBLE PRECISION NOT NULL DEFAULT 100,
    day_index DOUBLE PRECISION NOT NULL DEFAULT 0,
    coverage DOUBLE PRECISION NOT NULL DEFAULT 0,
    model_spread DOUBLE PRECISION,
    stale BOOLEAN NOT NULL DEFAULT false,
    weather_model TEXT NOT NULL DEFAULT '',
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (user_id, target_date, issued_on, algorithm_version)
);

CREATE INDEX IF NOT EXISTS idx_forecast_archive_user_target
    ON forecast_archive (user_id, target_date, issued_on);
