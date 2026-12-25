package store

import (
	"context"

	"psp/internal/model"
)

const digestMaxAttempts = 5

func (s *Store) DigestReady(ctx context.Context, userID int64, localDay string) (bool, error) {
	var ready bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM users u
			LEFT JOIN digest_deliveries d ON d.user_id = u.id AND d.local_day = $2::text::date
			WHERE u.id = $1 AND u.last_digest_on IS DISTINCT FROM $2::text::date
			  AND (d.user_id IS NULL OR (d.sent_at IS NULL AND d.attempts < $3 AND d.retry_at <= statement_timestamp()))
		)`, userID, localDay, digestMaxAttempts).Scan(&ready)
	return ready, err
}

// ClaimDigest reserves the next attempt before sending so concurrent workers share the same retry schedule.
func (s *Store) ClaimDigest(ctx context.Context, u model.User, localDay string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO digest_deliveries (user_id, local_day, attempts, retry_at)
		SELECT id, $2::text::date, 1, statement_timestamp() + interval '1 minute'
		FROM users
		WHERE id = $1 AND last_digest_on IS DISTINCT FROM $2::text::date
		  AND notify_hour = $3 AND webhook_url = $4 AND timezone = $5
		  AND latitude = $6 AND longitude = $7 AND locale = $8
		ON CONFLICT (user_id, local_day) DO UPDATE
		SET attempts = digest_deliveries.attempts + 1,
		    retry_at = statement_timestamp() + interval '1 minute' *
		        CASE digest_deliveries.attempts WHEN 1 THEN 5 WHEN 2 THEN 25 ELSE 125 END
		WHERE digest_deliveries.sent_at IS NULL
		  AND digest_deliveries.attempts < $9
		  AND digest_deliveries.retry_at <= statement_timestamp()`,
		u.ID, localDay, u.NotifyHour, u.WebhookURL, u.Timezone, u.Latitude, u.Longitude, u.Locale, digestMaxAttempts)
	return tag.RowsAffected() == 1, err
}

func (s *Store) MarkDigest(ctx context.Context, userID int64, localDay string) error {
	_, err := s.pool.Exec(ctx, `
		WITH sent AS (
			UPDATE digest_deliveries SET sent_at = COALESCE(sent_at, statement_timestamp())
			WHERE user_id = $1 AND local_day = $2::text::date
			RETURNING sent_at
		)
		UPDATE users SET last_digest_on = $2::text::date, last_digest_at = sent.sent_at
		FROM sent WHERE id = $1 AND (last_digest_at IS NULL OR last_digest_at <= sent.sent_at)`, userID, localDay)
	return err
}
