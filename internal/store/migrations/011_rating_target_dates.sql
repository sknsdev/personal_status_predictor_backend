-- One editable rating per target local day, independent from the local date
-- when it was entered. Revisions preserve previous values, and request ids
-- make offline retries idempotent.
ALTER TABLE ratings
    ADD COLUMN IF NOT EXISTS first_received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS received_at TIMESTAMPTZ NOT NULL DEFAULT now();

-- Existing rows have no server receipt timestamp; rated_at is the closest
-- historical proxy and matches the old rated_on-based submission date.
UPDATE ratings SET received_at = rated_at, first_received_at = rated_at;
UPDATE ratings SET rated_for = rated_on WHERE rated_for IS NULL;
ALTER TABLE ratings ALTER COLUMN rated_for SET NOT NULL;

CREATE TABLE IF NOT EXISTS rating_revisions (
    id BIGSERIAL PRIMARY KEY,
    rating_id BIGINT NOT NULL REFERENCES ratings(id) ON DELETE CASCADE,
    value INT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    rated_at TIMESTAMPTZ NOT NULL,
    rated_on DATE NOT NULL,
    rated_for DATE NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    archived_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    legacy_id BIGINT
);
CREATE INDEX IF NOT EXISTS idx_rating_revisions_rating_receipt
    ON rating_revisions (rating_id, received_at DESC, id DESC) WHERE legacy_id IS NULL;

-- Older clients could store two rows for the same target day (one per
-- submission date). Keep the latest submission and archive the rest.
WITH ranked AS (
    SELECT r.*, first_value(id) OVER (
        PARTITION BY user_id, rated_for ORDER BY rated_at DESC, id DESC
    ) AS kept_id
    FROM ratings r
), archived AS (
    INSERT INTO rating_revisions (rating_id, value, note, rated_at, rated_on, rated_for, received_at, legacy_id)
    SELECT kept_id, value, note, rated_at, rated_on, rated_for, received_at, id
    FROM ranked WHERE id <> kept_id
    RETURNING legacy_id
)
DELETE FROM ratings WHERE id IN (SELECT legacy_id FROM archived);

ALTER TABLE ratings DROP CONSTRAINT IF EXISTS ratings_user_id_rated_on_key;
ALTER TABLE ratings DROP CONSTRAINT IF EXISTS ratings_user_target_key;
ALTER TABLE ratings ADD CONSTRAINT ratings_user_target_key UNIQUE (user_id, rated_for);
CREATE INDEX IF NOT EXISTS idx_ratings_user_target ON ratings (user_id, rated_for);

CREATE TABLE IF NOT EXISTS rating_requests (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL,
    rating_id BIGINT NOT NULL REFERENCES ratings(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, request_id)
);
CREATE INDEX IF NOT EXISTS idx_rating_requests_rating_id ON rating_requests (rating_id);

CREATE OR REPLACE FUNCTION psp_archive_rating_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO rating_revisions (rating_id, value, note, rated_at, rated_on, rated_for, received_at)
    VALUES (OLD.id, OLD.value, OLD.note, OLD.rated_at, OLD.rated_on, OLD.rated_for, OLD.received_at);
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS ratings_archive_revision ON ratings;
CREATE TRIGGER ratings_archive_revision BEFORE UPDATE OF received_at ON ratings
    FOR EACH ROW WHEN (OLD.received_at IS DISTINCT FROM NEW.received_at)
    EXECUTE FUNCTION psp_archive_rating_revision();
