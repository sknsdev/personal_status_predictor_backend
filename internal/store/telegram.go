package store

import (
	"context"
	"time"

	"psp/internal/model"

	"github.com/jackc/pgx/v5"
)

func (s *Store) CreateTelegramLink(ctx context.Context, userID int64, codeHash []byte, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO telegram_link_codes (user_id, code_hash, expires_at) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET code_hash = EXCLUDED.code_hash, expires_at = EXCLUDED.expires_at`,
		userID, codeHash, expiresAt)
	return err
}

func (s *Store) RedeemTelegramLink(ctx context.Context, codeHash, tokenHash []byte) (*model.User, error) {
	var user *model.User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		user, err = scanUser(tx.QueryRow(ctx, `
			WITH claimed AS (
				DELETE FROM telegram_link_codes WHERE code_hash = $1 AND expires_at > now() RETURNING user_id
			)
			SELECT `+userCols+` FROM users WHERE id = (SELECT user_id FROM claimed)`, codeHash))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO telegram_sessions (user_id, token_hash) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash`, user.ID, tokenHash)
		return err
	})
	return user, err
}

func (s *Store) GetTelegramUserByToken(ctx context.Context, tokenHash []byte) (*model.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT `+userCols+` FROM users WHERE id = (SELECT user_id FROM telegram_sessions WHERE token_hash = $1)`,
		tokenHash))
}

// HasTelegramSession reports whether the user has an active bot session.
func (s *Store) HasTelegramSession(ctx context.Context, userID int64) (bool, error) {
	var linked bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM telegram_sessions WHERE user_id = $1)`, userID).Scan(&linked)
	return linked, err
}

// RevokeTelegramSession accepts nil for a signed-in primary client. A bot can revoke only its own session.
func (s *Store) RevokeTelegramSession(ctx context.Context, userID int64, tokenHash []byte) error {
	_, err := s.pool.Exec(ctx, `
		WITH cleared_codes AS (
			DELETE FROM telegram_link_codes WHERE user_id = $1 AND $2::bytea IS NULL
		)
		DELETE FROM telegram_sessions WHERE user_id = $1 AND ($2::bytea IS NULL OR token_hash = $2)`,
		userID, tokenHash)
	return err
}
