CREATE TABLE IF NOT EXISTS observation_rollup_pending (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    local_day DATE NOT NULL,
    PRIMARY KEY (user_id, local_day)
);

CREATE INDEX IF NOT EXISTS idx_ratings_user_target_day ON ratings (user_id, rated_for);

CREATE OR REPLACE FUNCTION psp_observation_timezone(zone TEXT) RETURNS TEXT
LANGUAGE plpgsql STABLE AS $$
BEGIN
    PERFORM now() AT TIME ZONE zone;
    RETURN COALESCE(zone, 'UTC');
EXCEPTION WHEN invalid_parameter_value THEN
    RETURN 'UTC';
END
$$;

CREATE OR REPLACE FUNCTION psp_queue_observation_rollup() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    observation_timezone TEXT;
BEGIN
    SELECT psp_observation_timezone(timezone) INTO observation_timezone
    FROM users WHERE id = NEW.user_id FOR SHARE;
    INSERT INTO observation_rollup_pending (user_id, local_day)
    VALUES (NEW.user_id, (NEW.observed_at AT TIME ZONE observation_timezone)::date)
    ON CONFLICT (user_id, local_day) DO UPDATE SET local_day = EXCLUDED.local_day;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION psp_requeue_observation_days() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    observation_timezone TEXT := psp_observation_timezone(NEW.timezone);
BEGIN
    INSERT INTO observation_rollup_pending (user_id, local_day)
    SELECT DISTINCT NEW.id, (o.observed_at AT TIME ZONE observation_timezone)::date
    FROM observations o WHERE o.user_id = NEW.id
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END
$$;

CREATE OR REPLACE TRIGGER users_requeue_observations AFTER UPDATE OF timezone ON users
FOR EACH ROW WHEN (OLD.timezone IS DISTINCT FROM NEW.timezone)
EXECUTE FUNCTION psp_requeue_observation_days();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'observations'::regclass
          AND tgname = 'observations_enqueue_rollup'
    ) THEN
        CREATE TRIGGER observations_enqueue_rollup AFTER INSERT ON observations
        FOR EACH ROW EXECUTE FUNCTION psp_queue_observation_rollup();

        WITH zones AS MATERIALIZED (
            SELECT id, psp_observation_timezone(timezone) AS tz FROM users
        )
        INSERT INTO observation_rollup_pending (user_id, local_day)
        SELECT DISTINCT o.user_id, (o.observed_at AT TIME ZONE u.tz)::date
        FROM observations o JOIN zones u ON u.id = o.user_id
        ON CONFLICT DO NOTHING;
    END IF;
END
$$;
