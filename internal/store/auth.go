package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"psp/internal/model"
)

// auth.go — SQL для email/пароля и OAuth (миграция 007_auth.sql).

// normalizeEmail — каноническая форма email: trim + lower.
// Partial unique index idx_users_email построен по email, поэтому все
// записи и поиски обязаны использовать нормализованное значение.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// CreateUserWithAuth создаёт пользователя с email/паролем (любой из них может
// быть пустым; для OAuth-регистрации passwordHash пуст). lat/lon задаются
// только парой: если хотя бы одна координата nil, локация не сохраняется
// (latitude/longitude = NULL → location_set=false). birthDate "" трактуется
// как «не задана». При занятом email возвращает ErrEmailTaken (включая гонку
// по unique-индексу).
func (s *Store) CreateUserWithAuth(ctx context.Context, email, passwordHash, name string, lat, lon *float64, tz, locale string, birthDate *string, sunSign string) (*model.User, error) {
	email = normalizeEmail(email)
	if tz == "" {
		tz = "UTC"
	}
	if locale == "" {
		locale = "en"
	}
	var emailVal any
	if email != "" {
		emailVal = email
	}
	var hashVal any
	if passwordHash != "" {
		hashVal = passwordHash
	}
	var latVal, lonVal any
	if lat != nil && lon != nil {
		latVal, lonVal = *lat, *lon
	}
	if birthDate != nil && *birthDate == "" {
		birthDate = nil
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO users (name, email, password_hash, latitude, longitude, timezone, locale, api_token, birth_date, sun_sign)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING `+userCols,
		name, emailVal, hashVal, latVal, lonVal, tz, locale, newToken(), birthDate, sunSignOrNULL(sunSign))
	u, err := scanUser(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrEmailTaken
		}
		return nil, err
	}
	return u, nil
}

// GetUserByEmail — пользователь по email (без учёта регистра/пробелов).
// ErrNotFound, если email не занят.
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, ErrNotFound
	}
	row := s.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE email = $1`, email)
	return scanUser(row)
}

// UpdatePasswordHash устанавливает новый bcrypt-хеш пароля.
func (s *Store) UpdatePasswordHash(ctx context.Context, id int64, hash string) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1
		 RETURNING `+userCols, id, hash)
	return scanUser(row)
}

// --- OAuth: привязки пользователь ↔ провайдер ---

// GetOAuthLink — привязка по (provider, provider_user_id): id пользователя
// и email из профиля провайдера. ErrNotFound, если привязки нет.
func (s *Store) GetOAuthLink(ctx context.Context, provider, providerUserID string) (userID int64, email string, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT user_id, COALESCE(email, '') FROM user_oauth
		 WHERE provider = $1 AND provider_user_id = $2`,
		provider, providerUserID).Scan(&userID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	return userID, email, err
}

// LinkOAuth привязывает провайдер-аккаунт к пользователю.
// ErrOAuthAlreadyLinked — провайдер уже привязан к этому пользователю
// (idx_user_oauth_user_provider) или этот провайдер-аккаунт уже привязан
// к другому (PK provider, provider_user_id).
func (s *Store) LinkOAuth(ctx context.Context, userID int64, provider, providerUserID, email string) error {
	email = normalizeEmail(email)
	var emailVal any
	if email != "" {
		emailVal = email
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_oauth (provider, provider_user_id, user_id, email)
		 VALUES ($1, $2, $3, $4)`,
		provider, providerUserID, userID, emailVal)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrOAuthAlreadyLinked
		}
		if isForeignKeyViolation(err) {
			// user_id не существует (пользователь удалён во время flow).
			return ErrNotFound
		}
		return err
	}
	return nil
}

// UnlinkOAuth отвязывает провайдера от пользователя. В транзакции с
// блокировкой строки пользователя проверяет, что после отвязки останется
// хотя бы один способ входа (пароль или другая привязка): иначе
// ErrOAuthLastMethod и откат. ErrNotFound — провайдер не был привязан.
func (s *Store) UnlinkOAuth(ctx context.Context, userID int64, provider string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var hasPassword bool
	err = tx.QueryRow(ctx,
		`SELECT password_hash IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, userID).
		Scan(&hasPassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`DELETE FROM user_oauth WHERE user_id = $1 AND provider = $2`, userID, provider)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if !hasPassword {
		var left int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM user_oauth WHERE user_id = $1`, userID).Scan(&left); err != nil {
			return err
		}
		if left == 0 {
			return ErrOAuthLastMethod
		}
	}
	return tx.Commit(ctx)
}

// GetOAuthProviders — отсортированный список провайдеров пользователя.
func (s *Store) GetOAuthProviders(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT provider FROM user_oauth WHERE user_id = $1 ORDER BY provider`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, 3)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetUserByOAuth — пользователь, привязанный к (provider, provider_user_id).
func (s *Store) GetUserByOAuth(ctx context.Context, provider, providerUserID string) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users
		 WHERE id = (SELECT user_id FROM user_oauth WHERE provider = $1 AND provider_user_id = $2)`,
		provider, providerUserID)
	return scanUser(row)
}

// --- OAuth: flow (state/poll) ---

// OAuthFlow — строка таблицы oauth_flows. В БД хранится только SHA-256
// poll_token'а (PollTokenHash), сам poll_token клиенту отдаётся один раз.
type OAuthFlow struct {
	State         string
	PollTokenHash string
	Provider      string
	Mode          string // login | link
	LinkUserID    *int64
	Locale        string
	CodeVerifier  string
	Status        string // pending | authorized | error
	ResultUserID  *int64
	ErrorCode     string
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

const oauthFlowCols = `state, poll_token_hash, provider, mode, link_user_id, locale, code_verifier,
	status, result_user_id, error_code, created_at, expires_at`

func scanOAuthFlow(row pgx.Row) (*OAuthFlow, error) {
	var f OAuthFlow
	err := row.Scan(&f.State, &f.PollTokenHash, &f.Provider, &f.Mode, &f.LinkUserID, &f.Locale,
		&f.CodeVerifier, &f.Status, &f.ResultUserID, &f.ErrorCode, &f.CreatedAt, &f.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// CreateOAuthFlow сохраняет новый flow. Пустые Mode/Locale/Status получают
// значения по умолчанию ('login'/'en'/'pending'); CreatedAt/ExpiresAt
// заполняются вызывающим (или now()/now()+10min, если нулевые).
func (s *Store) CreateOAuthFlow(ctx context.Context, f OAuthFlow) error {
	if f.Mode == "" {
		f.Mode = "login"
	}
	if f.Locale == "" {
		f.Locale = "en"
	}
	if f.Status == "" {
		f.Status = "pending"
	}
	now := time.Now().UTC()
	if f.CreatedAt.IsZero() {
		f.CreatedAt = now
	}
	if f.ExpiresAt.IsZero() {
		f.ExpiresAt = now.Add(10 * time.Minute)
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_flows (state, poll_token_hash, provider, mode, link_user_id, locale, code_verifier, status, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		f.State, f.PollTokenHash, f.Provider, f.Mode, f.LinkUserID, f.Locale, f.CodeVerifier,
		f.Status, f.CreatedAt, f.ExpiresAt)
	return err
}

// GetOAuthFlowByState — flow по state (callback).
func (s *Store) GetOAuthFlowByState(ctx context.Context, state string) (*OAuthFlow, error) {
	if state == "" {
		return nil, ErrNotFound
	}
	return scanOAuthFlow(s.pool.QueryRow(ctx,
		`SELECT `+oauthFlowCols+` FROM oauth_flows WHERE state = $1`, state))
}

// GetOAuthFlowByPollToken — flow по сырому poll_token из тела poll-запроса.
// В БД сравнивается только SHA-256 (hex) — сам токен не хранится.
func (s *Store) GetOAuthFlowByPollToken(ctx context.Context, pollToken string) (*OAuthFlow, error) {
	if pollToken == "" {
		return nil, ErrNotFound
	}
	sum := sha256.Sum256([]byte(pollToken))
	return scanOAuthFlow(s.pool.QueryRow(ctx,
		`SELECT `+oauthFlowCols+` FROM oauth_flows WHERE poll_token_hash = $1`, hex.EncodeToString(sum[:])))
}

// UpdateOAuthFlow фиксирует результат flow: status='authorized' +
// resultUserID, либо status='error' + errorCode.
func (s *Store) UpdateOAuthFlow(ctx context.Context, state, status string, resultUserID *int64, errorCode string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE oauth_flows SET status = $2, result_user_id = $3, error_code = $4 WHERE state = $1`,
		state, status, resultUserID, errorCode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteExpiredOAuthFlows удаляет просроченные flow (вызывается при старте
// нового flow, чтобы таблица не росла).
func (s *Store) DeleteExpiredOAuthFlows(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM oauth_flows WHERE expires_at < now()`)
	return err
}

// DeleteOAuthFlow удаляет flow по state (например, после ответа 410).
func (s *Store) DeleteOAuthFlow(ctx context.Context, state string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM oauth_flows WHERE state = $1`, state)
	return err
}
