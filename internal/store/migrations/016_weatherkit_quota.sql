CREATE TABLE IF NOT EXISTS weatherkit_quota_monthly (
    scope TEXT NOT NULL CHECK (char_length(scope) > 0),
    month_start TIMESTAMPTZ NOT NULL,
    reservations BIGINT NOT NULL DEFAULT 0 CHECK (reservations >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, month_start)
);

CREATE INDEX IF NOT EXISTS idx_weatherkit_quota_monthly_month_start
    ON weatherkit_quota_monthly (month_start);

CREATE TABLE IF NOT EXISTS weatherkit_quota_hourly (
    scope TEXT NOT NULL CHECK (char_length(scope) > 0),
    hour_start TIMESTAMPTZ NOT NULL,
    reservations BIGINT NOT NULL DEFAULT 0 CHECK (reservations >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, hour_start)
);

CREATE INDEX IF NOT EXISTS idx_weatherkit_quota_hourly_hour_start
    ON weatherkit_quota_hourly (hour_start);
