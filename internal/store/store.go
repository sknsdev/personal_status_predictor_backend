package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"psp/internal/model"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	ErrNotFound = errors.New("not found")
	// ErrEmailTaken — email уже занят (unique violation по idx_users_email).
	ErrEmailTaken = errors.New("email taken")
	// ErrOAuthAlreadyLinked — провайдер уже привязан (к этому пользователю
	// или этот провайдер-аккаунт уже привязан к другому).
	ErrOAuthAlreadyLinked = errors.New("oauth already linked")
	// ErrOAuthLastMethod — отвязка лишила бы пользователя последнего способа входа.
	ErrOAuthLastMethod = errors.New("oauth unlink last auth method")
)

// isUniqueViolation — ошибка PostgreSQL unique_violation (23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isForeignKeyViolation — ошибка PostgreSQL foreign_key_violation (23503).
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

type Store struct {
	pool *pgxpool.Pool
}

func Connect(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Ping — живость соединения с БД (для /healthz).
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate применяет новые SQL-файлы по порядку имени. При первом запуске
// с журналом прежние идемпотентные миграции безопасно повторяются.
func (s *Store) Migrate(ctx context.Context) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(710269335011)`); err != nil {
		return fmt.Errorf("lock schema migrations: %w", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS psp_schema_migrations (
		filename TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create schema migration journal: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		var applied bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM psp_schema_migrations WHERE filename = $1
		)`, e.Name()).Scan(&applied); err != nil {
			return fmt.Errorf("check migration %s: %w", e.Name(), err)
		}
		if applied {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("apply migration %s: %w", e.Name(), err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO psp_schema_migrations (filename) VALUES ($1)`, e.Name()); err != nil {
			return fmt.Errorf("record migration %s: %w", e.Name(), err)
		}
	}
	return tx.Commit(ctx)
}

func scanUser(row pgx.Row) (*model.User, error) {
	var u model.User
	err := row.Scan(userScanDest(&u)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// userScanDest — приёмники для userCols в том же порядке.
func userScanDest(u *model.User) []any {
	return []any{
		&u.ID, &u.Name, &u.Email,
		&u.Latitude, &u.Longitude, &u.LocationSet,
		&u.Timezone, &u.Locale, &u.HasPassword, &u.OAuthProviders,
		&u.PasswordHash, &u.ApiToken, &u.NotifyHour, &u.WebhookURL,
		&u.BirthDate, &u.SunSign, &u.CreatedAt, &u.UpdatedAt,
	}
}

// userCols — стабильный список колонок users для всех запросов.
// birth_date::text — YYYY-MM-DD; COALESCE для nullable sun_sign/email/координат;
// location_set = latitude IS NOT NULL; oauth_providers — отсортированный
// array_agg из user_oauth (пустой массив, если привязок нет).
const userCols = `id, name, COALESCE(email, ''), COALESCE(latitude, 0), COALESCE(longitude, 0), (latitude IS NOT NULL),
	timezone, locale, (password_hash IS NOT NULL),
	COALESCE((SELECT array_agg(provider ORDER BY provider) FROM user_oauth uo WHERE uo.user_id = users.id), ARRAY[]::text[]),
	COALESCE(password_hash, ''), api_token, notify_hour, webhook_url, birth_date::text, COALESCE(sun_sign, ''), created_at, updated_at`

// newToken — случайный API-токен (32 hex-символа).
func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// криптографический источник недоступен — падать нельзя,
		// но и слабый токен выдавать нельзя
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// CreateUser — birthDate "YYYY-MM-DD" или nil; пустая строка пишется как NULL.
// sunSign вычисляет вызывающий (internal/astro.SunSignAt), store остаётся чистым SQL-слоем.
func (s *Store) CreateUser(ctx context.Context, name string, lat, lon float64, tz, locale string, birthDate *string, sunSign string) (*model.User, error) {
	if tz == "" {
		tz = "UTC"
	}
	if locale == "" {
		locale = "en"
	}
	birthDate = birthDateOrNULL(birthDate)
	row := s.pool.QueryRow(ctx,
		`INSERT INTO users (name, latitude, longitude, timezone, locale, api_token, birth_date, sun_sign)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING `+userCols,
		name, lat, lon, tz, locale, newToken(), birthDate, sunSignOrNULL(sunSign))
	return scanUser(row)
}

// birthDateOrNULL — пустая строка означает «очищено» и пишется в DATE-колонку
// как NULL (pgx не умеет биндить "" в DATE).
func birthDateOrNULL(birthDate *string) *string {
	if birthDate != nil && *birthDate == "" {
		return nil
	}
	return birthDate
}

// sunSignOrNULL — пустой знак хранится как NULL.
func sunSignOrNULL(sign string) any {
	if sign == "" {
		return nil
	}
	return sign
}

func (s *Store) GetUser(ctx context.Context, id int64) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE id = $1`, id)
	return scanUser(row)
}

// GetUserByToken — аутентификация по основному API-токену или по
// ограниченному токену Telegram-сессии (его отзывает /telegram/unlink и
// перевыпуск основного токена).
func (s *Store) GetUserByToken(ctx context.Context, token string) (*model.User, error) {
	sum := sha256.Sum256([]byte(token))
	row := s.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users
		 WHERE api_token = $1
		    OR id = (SELECT user_id FROM telegram_sessions WHERE token_hash = $2)`,
		token, sum[:])
	return scanUser(row)
}

// ResetToken — перевыпуск API-токена (старый мгновенно перестаёт работать).
func (s *Store) ResetToken(ctx context.Context, id int64) (string, error) {
	var token string
	err := s.pool.QueryRow(ctx, `
		WITH rotated AS (
			UPDATE users SET api_token = $2, updated_at = now() WHERE id = $1 RETURNING api_token
		), cleared_codes AS (
			DELETE FROM telegram_link_codes WHERE user_id = $1 AND EXISTS (SELECT 1 FROM rotated)
		), revoked AS (
			DELETE FROM telegram_sessions WHERE user_id = $1 AND EXISTS (SELECT 1 FROM rotated)
		)
		SELECT api_token FROM rotated`,
		id, newToken()).Scan(&token)
	return token, err
}

// ListUsers — все пользователи (для фонового снапшотинга и дайджестов).
func (s *Store) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.User, 0, 8)
	for rows.Next() {
		var u model.User
		if err := rows.Scan(userScanDest(&u)...); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdateUser обновляет только переданные поля (nil — не трогать).
// birthDate: nil — не трогать; *"" — очистить; *"YYYY-MM-DD" — установить
// (sunSign пересчитывает вызывающий).
func (s *Store) UpdateUser(ctx context.Context, id int64, name *string, lat, lon *float64, tz, locale *string, birthDate *string, sunSign string) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`UPDATE users SET name = COALESCE($2, name),
		     latitude = CASE WHEN $3::double precision IS NULL AND $4::double precision IS NULL
		                     THEN latitude ELSE COALESCE($3, latitude, 0) END,
		     longitude = CASE WHEN $3 IS NULL AND $4 IS NULL
		                      THEN longitude ELSE COALESCE($4, longitude, 0) END,
		     timezone = COALESCE(NULLIF($5, ''), timezone),
		     locale = COALESCE(NULLIF($6, ''), locale),
		     birth_date = CASE WHEN $7::text IS NULL THEN birth_date ELSE NULLIF($7, '')::date END,
		     sun_sign = CASE WHEN $7 IS NULL THEN sun_sign WHEN $7 = '' THEN NULL ELSE $8 END,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+userCols,
		id, name, lat, lon, tz, locale, birthDate, sunSignOrNULL(sunSign))
	return scanUser(row)
}

// SetNotify — настройки утреннего дайджеста. nil = сбросить в NULL:
// hour=nil выключает дайджест, webhook=nil очищает адрес.
func (s *Store) SetNotify(ctx context.Context, id int64, hour *int, webhook *string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET notify_hour = $2, webhook_url = $3, updated_at = now()
		 WHERE id = $1`, id, hour, webhook)
	return err
}

// InsertObservationIfDue serializes live snapshot writes across server instances.
// A zero interval allows an explicit admin snapshot.
func (s *Store) InsertObservationIfDue(ctx context.Context, userID int64, lat, lon float64, payload []byte, interval time.Duration) (bool, error) {
	var inserted bool
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&id); err != nil {
			return err
		}
		// A separate statement sees snapshots committed while waiting for the row lock.
		tag, err := tx.Exec(ctx, `
			INSERT INTO observations (user_id, latitude, longitude, payload, observed_at)
			SELECT $1, $2, $3, $4, statement_timestamp()
			WHERE $5::bigint <= 0 OR NOT EXISTS (
				SELECT 1 FROM observations
				WHERE user_id = $1
				  AND observed_at > statement_timestamp() - $5::bigint * interval '1 microsecond'
			)`, id, lat, lon, payload, interval.Microseconds())
		inserted = tag.RowsAffected() == 1
		return err
	})
	return inserted && err == nil, err
}

// InsertObservationAt — снапшот с явным observed_at: для backfill истории,
// чтобы обучающие пары становились на свои дни, а не на момент вставки.
func (s *Store) InsertObservationAt(ctx context.Context, userID int64, lat, lon float64, observedAt time.Time, payload []byte) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO observations (user_id, latitude, longitude, payload, observed_at)
		 VALUES ($1, $2, $3, $4, $5)`,
		userID, lat, lon, payload, observedAt)
	return err
}

// LastObservationAt — время последнего снапшота пользователя (для дедупликации).
func (s *Store) LastObservationAt(ctx context.Context, userID int64) (time.Time, error) {
	var t *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT max(observed_at) FROM observations WHERE user_id = $1`, userID).Scan(&t)
	if err != nil {
		return time.Time{}, err
	}
	if t == nil {
		return time.Time{}, nil
	}
	return *t, nil
}

// Observation — строка истории условий.
type Observation struct {
	ID         int64
	ObservedAt time.Time
	Latitude   float64
	Longitude  float64
	Payload    []byte // JSON снапшота Conditions
}

func (s *Store) History(ctx context.Context, userID int64, from, to time.Time, limit int) ([]Observation, error) {
	if to.IsZero() {
		to = time.Now().UTC()
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, observed_at, latitude, longitude, payload
		 FROM observations
		 WHERE user_id = $1 AND observed_at >= $2 AND observed_at <= $3
		 ORDER BY observed_at DESC
		 LIMIT $4`,
		userID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Observation
	for rows.Next() {
		var o Observation
		if err := rows.Scan(&o.ID, &o.ObservedAt, &o.Latitude, &o.Longitude, &o.Payload); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ObservationsRange — снапшоты пользователя в полуоткрытом UTC-окне
// [from, to): нулевая граница не ограничивает. Снапшот ровно на границе
// попадает только в следующий день — локальное окно дня переводится в UTC
// вызывающим (таймзона — его дело). Порядок по времени.
func (s *Store) ObservationsRange(ctx context.Context, userID int64, from, to time.Time) ([]Observation, error) {
	q := `SELECT id, observed_at, latitude, longitude, payload
		 FROM observations WHERE user_id = $1`
	args := []any{userID}
	if !from.IsZero() {
		args = append(args, from)
		q += fmt.Sprintf(` AND observed_at >= $%d`, len(args))
	}
	if !to.IsZero() {
		args = append(args, to)
		q += fmt.Sprintf(` AND observed_at < $%d`, len(args))
	}
	q += ` ORDER BY observed_at`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Observation
	for rows.Next() {
		var o Observation
		if err := rows.Scan(&o.ID, &o.ObservedAt, &o.Latitude, &o.Longitude, &o.Payload); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ---- самооценки самочувствия ----

const ratingCols = `id, user_id, value, note, rated_at, rated_on, rated_for, received_at, first_received_at`

func scanRating(row pgx.Row) (*model.Rating, error) {
	var rt model.Rating
	var ratedOn, ratedFor time.Time
	err := row.Scan(&rt.ID, &rt.UserID, &rt.Value, &rt.Note, &rt.RatedAt, &ratedOn, &ratedFor, &rt.ReceivedAt, &rt.FirstReceivedAt)
	if err != nil {
		return nil, err
	}
	rt.RatedOn = ratedOn.Format("2006-01-02")
	rt.RatedFor = ratedFor.Format("2006-01-02")
	return &rt, nil
}

// loadLocation — надёжная загрузка IANA-зоны; "auto"/мусор → UTC.
func loadLocation(tz string) *time.Location {
	if tz == "" || tz == "auto" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// dayInLocation — календарный день момента в таймзоне пользователя.
// Оценка самочувствия привязывается к местному дню, а не к UTC-дню:
// пользователь в Токио и пользователь в Нью-Йорке оценивают каждый свой день.
func dayInLocation(t time.Time, tz string) string {
	return t.In(loadLocation(tz)).Format("2006-01-02")
}

// UpsertRating — оценка самочувствия за целевой местный день: повторная за
// тот же rated_for перезаписывает предыдущую запись и сохраняет ревизию.
// ratedFor пуст — целевым считается местный день момента ratedAt.
func (s *Store) UpsertRating(ctx context.Context, userID int64, value int, note string, ratedAt time.Time, ratedFor, tz string) (*model.Rating, error) {
	return s.UpsertRatingWithDiary(ctx, userID, value, note, ratedAt, ratedFor, tz, nil)
}

// UpsertRatingWithDiary keeps consent and symptom data out of generic rating exports.
func (s *Store) UpsertRatingWithDiary(ctx context.Context, userID int64, value int, note string, ratedAt time.Time, ratedFor, tz string, check *model.Checklist) (*model.Rating, error) {
	return s.UpsertRatingWithDiaryRequest(ctx, userID, value, note, ratedAt, ratedFor, tz, "", check)
}

// UpsertRatingWithDiaryRequest stores a rating for its target local day and
// makes retries with the same non-empty requestID idempotent. received_at is
// server time; rated_at and rated_on keep the client's entry day.
func (s *Store) UpsertRatingWithDiaryRequest(ctx context.Context, userID int64, value int, note string, ratedAt time.Time, ratedFor, tz, requestID string, check *model.Checklist) (*model.Rating, error) {
	ratedOn := dayInLocation(ratedAt, tz)
	if ratedFor == "" {
		ratedFor = ratedOn
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if requestID != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			fmt.Sprintf("%d|%s", userID, requestID)); err != nil {
			return nil, err
		}
		var existingID int64
		err := tx.QueryRow(ctx, `SELECT rating_id FROM rating_requests WHERE user_id = $1 AND request_id = $2`, userID, requestID).Scan(&existingID)
		if err == nil {
			rt, err := scanRating(tx.QueryRow(ctx, `SELECT `+ratingCols+` FROM ratings WHERE id = $1 AND user_id = $2`, existingID, userID))
			if err != nil {
				return nil, err
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, err
			}
			return rt, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}

	row := tx.QueryRow(ctx,
		`INSERT INTO ratings (user_id, value, note, rated_at, rated_on, rated_for)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (user_id, rated_for)
		 DO UPDATE SET value = EXCLUDED.value, note = EXCLUDED.note,
		               rated_at = EXCLUDED.rated_at, rated_on = EXCLUDED.rated_on,
		               received_at = now()
		 RETURNING `+ratingCols,
		userID, value, note, ratedAt, ratedOn, ratedFor)
	rt, err := scanRating(row)
	if err != nil {
		return nil, err
	}
	if requestID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO rating_requests (user_id, request_id, rating_id) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, request_id) DO NOTHING`, userID, requestID, rt.ID); err != nil {
			return nil, err
		}
	}
	if check != nil {
		if err := saveDiary(ctx, tx, userID, ratedFor, *check); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return rt, nil
}

// ListRatings — оценки пользователя, сначала за более свежие целевые дни.
func (s *Store) ListRatings(ctx context.Context, userID int64, limit int) ([]model.Rating, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+ratingCols+`
		 FROM ratings WHERE user_id = $1
		 ORDER BY rated_for DESC, rated_at DESC, id DESC
		 LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Rating, 0, limit)
	for rows.Next() {
		rt, err := scanRating(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rt)
	}
	return out, rows.Err()
}

// RatingRevisions returns archived versions of a user's rating, newest first.
func (s *Store) RatingRevisions(ctx context.Context, userID, ratingID int64, limit int) ([]model.RatingRevision, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT rv.id, rv.rating_id, rv.value, rv.note, rv.rated_on, rv.rated_for, rv.rated_at, rv.received_at, rv.archived_at
		FROM rating_revisions rv JOIN ratings r ON r.id = rv.rating_id
		WHERE r.user_id = $1 AND rv.rating_id = $2
		ORDER BY rv.received_at DESC, rv.id DESC LIMIT $3`, userID, ratingID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.RatingRevision, 0, 4)
	for rows.Next() {
		var rv model.RatingRevision
		var ratedOn, ratedFor time.Time
		if err := rows.Scan(&rv.ID, &rv.RatingID, &rv.Value, &rv.Note, &ratedOn, &ratedFor, &rv.RatedAt, &rv.ReceivedAt, &rv.ArchivedAt); err != nil {
			return nil, err
		}
		rv.RatedOn = ratedOn.Format("2006-01-02")
		rv.RatedFor = ratedFor.Format("2006-01-02")
		out = append(out, rv)
	}
	return out, rows.Err()
}

// ---- дневные rollup-агрегаты (day_conditions) ----

// DayRollup — агрегат условий одного локального дня пользователя.
// Нулевой агрегат = «блока нет ни в одном снапшоте дня» — та же конвенция
// «неизвестно», что в coreVals wellbeing. DayIndex — округлённый индекс
// качества дня, nil — не посчитан (полезных снапшотов не было).
type DayRollup struct {
	UserID   int64
	LocalDay string // YYYY-MM-DD в таймзоне пользователя
	NObs     int    // снапшотов дня

	TempMean, TempMin, TempMax             float64
	PressureMean, PressureMin, PressureMax float64
	HumidityMean                           float64
	UVMax, WindMax                         float64
	PrecipSum                              float64
	EAQIMean, PM25Mean                     float64
	PollenMax, KpMax, DaylightH            float64
	DayIndex                               *int
}

// ResidualRow — обучающая пара «дневные условия → оценка за этот день»:
// оценка соединена с агрегатом своего rated_for, а не с ближайшим снапшотом.
type ResidualRow struct {
	Rollup    DayRollup
	Value     int
	Payload   []byte
	Submitted string
}

// dayRollupCols — стабильный список колонок day_conditions для всех чтений.
// COALESCE: NULL-агрегат читается как 0 («неизвестно»); local_day без каста —
// DATE (OID 1082) сканируется pgx в time.Time, а ::text — нет.
const dayRollupCols = `user_id, local_day, n_obs,
	COALESCE(temp_mean,0), COALESCE(temp_min,0), COALESCE(temp_max,0),
	COALESCE(pressure_mean,0), COALESCE(pressure_min,0), COALESCE(pressure_max,0),
	COALESCE(humidity_mean,0), COALESCE(uv_max,0), COALESCE(wind_max,0),
	COALESCE(precip_sum,0), COALESCE(eaqi_mean,0), COALESCE(pm25_mean,0),
	COALESCE(pollen_max,0), COALESCE(kp_max,0), COALESCE(daylight_h,0),
	day_index`

// dayRollupScanDest — приёмники для dayRollupCols: день читается как time.Time.
func dayRollupScanDest(r *DayRollup, day *time.Time) []any {
	return []any{&r.UserID, day, &r.NObs,
		&r.TempMean, &r.TempMin, &r.TempMax,
		&r.PressureMean, &r.PressureMin, &r.PressureMax,
		&r.HumidityMean, &r.UVMax, &r.WindMax,
		&r.PrecipSum, &r.EAQIMean, &r.PM25Mean,
		&r.PollenMax, &r.KpMax, &r.DaylightH,
		&r.DayIndex}
}

// A synthetic backfill after retention may have fewer snapshots than the stored day.
func upsertDayRollup(ctx context.Context, tx pgx.Tx, r DayRollup) (bool, error) {
	tag, err := tx.Exec(ctx,
		`INSERT INTO day_conditions (user_id, local_day, n_obs,
			temp_mean, temp_min, temp_max,
			pressure_mean, pressure_min, pressure_max,
			humidity_mean, uv_max, wind_max,
			precip_sum, eaqi_mean, pm25_mean,
			pollen_max, kp_max, daylight_h, day_index)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		 ON CONFLICT (user_id, local_day) DO UPDATE SET
		   n_obs = EXCLUDED.n_obs,
		   temp_mean = EXCLUDED.temp_mean, temp_min = EXCLUDED.temp_min, temp_max = EXCLUDED.temp_max,
		   pressure_mean = EXCLUDED.pressure_mean, pressure_min = EXCLUDED.pressure_min, pressure_max = EXCLUDED.pressure_max,
		   humidity_mean = EXCLUDED.humidity_mean, uv_max = EXCLUDED.uv_max, wind_max = EXCLUDED.wind_max,
		   precip_sum = EXCLUDED.precip_sum, eaqi_mean = EXCLUDED.eaqi_mean, pm25_mean = EXCLUDED.pm25_mean,
		   pollen_max = EXCLUDED.pollen_max, kp_max = EXCLUDED.kp_max, daylight_h = EXCLUDED.daylight_h,
		   day_index = EXCLUDED.day_index
		 WHERE day_conditions.n_obs <= EXCLUDED.n_obs`,
		r.UserID, r.LocalDay, r.NObs,
		r.TempMean, r.TempMin, r.TempMax,
		r.PressureMean, r.PressureMin, r.PressureMax,
		r.HumidityMean, r.UVMax, r.WindMax,
		r.PrecipSum, r.EAQIMean, r.PM25Mean,
		r.PollenMax, r.KpMax, r.DaylightH, r.DayIndex)
	return tag.RowsAffected() > 0, err
}

// DayRollups — дни пользователя с local_day >= since ("YYYY-MM-DD";
// пусто — вся история), по возрастанию дней. Долговременные персональные
// нормы: retention observations эту таблицу не трогает.
func (s *Store) DayRollups(ctx context.Context, userID int64, since string) ([]DayRollup, error) {
	q := `SELECT ` + dayRollupCols + `
		 FROM day_conditions WHERE user_id = $1`
	args := []any{userID}
	if since != "" {
		args = append(args, since)
		q += fmt.Sprintf(` AND local_day >= $%d`, len(args))
	}
	q += ` ORDER BY local_day`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DayRollup, 0, 16)
	for rows.Next() {
		var r DayRollup
		var day time.Time
		if err := rows.Scan(dayRollupScanDest(&r, &day)...); err != nil {
			return nil, err
		}
		r.LocalDay = day.Format("2006-01-02")
		out = append(out, r)
	}
	return out, rows.Err()
}

// TrainingResiduals — обучающие пары «дневные условия → оценка за этот
// день»: каждая оценка соединяется с rollup-агрегатом своего rated_for.
// Гейт n_obs >= 4 — дни с малым числом снапшотов не учатся: агрегат
// по одному-двум снапшотам слишком шумный.
func (s *Store) TrainingResiduals(ctx context.Context, userID int64) ([]ResidualRow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT d.user_id, d.local_day, d.n_obs,
		 COALESCE(d.temp_mean,0), COALESCE(d.temp_min,0), COALESCE(d.temp_max,0),
		 COALESCE(d.pressure_mean,0), COALESCE(d.pressure_min,0), COALESCE(d.pressure_max,0),
		 COALESCE(d.humidity_mean,0), COALESCE(d.uv_max,0), COALESCE(d.wind_max,0),
		 COALESCE(d.precip_sum,0), COALESCE(d.eaqi_mean,0), COALESCE(d.pm25_mean,0),
		 COALESCE(d.pollen_max,0), COALESCE(d.kp_max,0), COALESCE(d.daylight_h,0),
		 d.day_index, r.value, obs.payload,
		 to_char(r.received_at AT TIME ZONE psp_observation_timezone(u.timezone),'YYYY-MM-DD')
		 FROM ratings r JOIN users u ON u.id = r.user_id
         JOIN day_conditions d ON d.user_id = r.user_id AND d.local_day = r.rated_for
		 LEFT JOIN LATERAL (
		     SELECT o.payload FROM observations o
		     WHERE o.user_id = r.user_id
		       AND o.observed_at >= (r.rated_for::timestamp AT TIME ZONE psp_observation_timezone(u.timezone))
		       AND o.observed_at < ((r.rated_for+1)::timestamp AT TIME ZONE psp_observation_timezone(u.timezone))
		       AND jsonb_typeof(o.payload->'weather') = 'object'
		       AND jsonb_typeof(o.payload->'day_index'->'score') = 'number'
		     ORDER BY o.observed_at DESC, o.id DESC LIMIT 1
		 ) obs ON true
		 WHERE r.user_id = $1 AND d.n_obs >= 4
		   AND d.local_day < (now() AT TIME ZONE psp_observation_timezone(u.timezone))::date
		 ORDER BY d.local_day`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ResidualRow, 0, 8)
	for rows.Next() {
		var res ResidualRow
		var day time.Time
		dest := append(dayRollupScanDest(&res.Rollup, &day), &res.Value, &res.Payload, &res.Submitted)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		res.Rollup.LocalDay = day.Format("2006-01-02")
		out = append(out, res)
	}
	return out, rows.Err()
}

// TrainSample — оценка + дневной снапшот условий (обучающая пара).
type TrainSample struct {
	Day, Submitted string
	Value          int
	Payload        []byte // JSON Conditions
}

// TrainingSamples — все обучающие пары пользователя: каждая оценка
// соединяется с последним снимком погоды за местную дату rated_for.
func (s *Store) TrainingSamples(ctx context.Context, userID int64) ([]TrainSample, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.value, obs.payload, to_char(r.rated_for,'YYYY-MM-DD'),
		        to_char((r.first_received_at AT TIME ZONE psp_observation_timezone(u.timezone))::date,'YYYY-MM-DD')
         FROM ratings r
         JOIN users u ON u.id=r.user_id
         JOIN LATERAL (
             SELECT o.payload FROM observations o
             WHERE o.user_id=r.user_id
               AND o.observed_at >= (r.rated_for::timestamp AT TIME ZONE psp_observation_timezone(u.timezone))
               AND o.observed_at < ((r.rated_for+1)::timestamp AT TIME ZONE psp_observation_timezone(u.timezone))
               AND jsonb_typeof(o.payload->'weather')='object'
             ORDER BY o.observed_at DESC LIMIT 1
         ) obs ON true
         WHERE r.user_id=$1 AND r.rated_for IS NOT NULL
         ORDER BY r.rated_for`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TrainSample, 0, 8)
	for rows.Next() {
		var smp TrainSample
		if err := rows.Scan(&smp.Value, &smp.Payload, &smp.Day, &smp.Submitted); err != nil {
			return nil, err
		}
		out = append(out, smp)
	}
	return out, rows.Err()
}

// ---- экспорт и забота о данных ----

// ExportPair — строка экспорта: оценка + снапшот условий того дня.
type ExportPair struct {
	RatedOn  string
	RatedFor string
	Value    int
	Note     string
	RatedAt  time.Time
	Payload  []byte
}

// ExportPairs — вся личная история пользователя (оценки + снимки условий)
// для GDPR-экспорта: пары «оценка за день → условия этого дня».
func (s *Store) ExportPairs(ctx context.Context, userID int64) ([]ExportPair, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.rated_on::text, r.rated_for::text, r.value, r.note, r.rated_at, obs.payload
		 FROM ratings r
		 LEFT JOIN LATERAL (
		     SELECT o.payload
		     FROM observations o
		     WHERE o.user_id = r.user_id
		       AND o.observed_at BETWEEN r.rated_at - interval '6 hours'
		                              AND r.rated_at + interval '6 hours'
		     ORDER BY abs(extract(epoch FROM (o.observed_at - r.rated_at)))
		     LIMIT 1
		 ) obs ON true
		 WHERE r.user_id = $1
		 ORDER BY r.rated_for, r.rated_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ExportPair, 0, 16)
	for rows.Next() {
		var p ExportPair
		if err := rows.Scan(&p.RatedOn, &p.RatedFor, &p.Value, &p.Note, &p.RatedAt, &p.Payload); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneObservations preserves pending aggregates and the local days used for
// training. A rating submitted tomorrow for today can use features lagged by
// three days, so the four preceding local days must remain eligible for ratings.
func (s *Store) PruneObservations(ctx context.Context, days int) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx,
		`WITH zones AS MATERIALIZED (
		     SELECT id, psp_observation_timezone(timezone) AS tz FROM users
		 ), candidates AS (
		     SELECT o.id, o.user_id, o.observed_at,
		            (o.observed_at AT TIME ZONE u.tz)::date AS local_day
		     FROM observations o JOIN zones u ON u.id = o.user_id
		     WHERE o.observed_at < now() - make_interval(days => $1)
		       AND (o.observed_at AT TIME ZONE u.tz)::date <
		           ((now() - make_interval(days => $1)) AT TIME ZONE u.tz)::date
		       AND (o.observed_at AT TIME ZONE u.tz)::date < (now() AT TIME ZONE u.tz)::date - 4
		 )
		 DELETE FROM observations o USING candidates c
		 WHERE o.id = c.id
		   AND EXISTS (
		       SELECT 1 FROM day_conditions d
		       WHERE d.user_id = c.user_id AND d.local_day = c.local_day
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM observation_rollup_pending p
		       WHERE p.user_id = c.user_id AND p.local_day = c.local_day
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM ratings r
		       WHERE r.user_id = c.user_id
		         AND r.rated_for BETWEEN c.local_day AND c.local_day + 3
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM symptom_diary d
		       WHERE d.user_id = c.user_id
		         AND d.local_day BETWEEN c.local_day AND c.local_day + 3
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM ratings r
		       WHERE r.user_id = c.user_id
		         AND r.rated_at BETWEEN c.observed_at - interval '6 hours'
		                            AND c.observed_at + interval '6 hours'
		   )`, days)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ---- админ-слой ----

// Stats — счётчики для дашборда админки.
type Stats struct {
	Users        int64      `json:"users"`
	Observations int64      `json:"observations"`
	Ratings      int64      `json:"ratings"`
	LastObsAt    *time.Time `json:"last_observation_at"`
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.pool.QueryRow(ctx,
		`SELECT
		   (SELECT count(*) FROM users),
		   (SELECT count(*) FROM observations),
		   (SELECT count(*) FROM ratings),
		   (SELECT max(observed_at) FROM observations)`).
		Scan(&st.Users, &st.Observations, &st.Ratings, &st.LastObsAt)
	if err != nil {
		return Stats{}, err
	}
	return st, nil
}

// UserStat — пользователь + агрегаты для таблицы админки.
// model.User встроен: его поля сериализуются инлайн.
type UserStat struct {
	model.User
	RatingsCount int64      `json:"ratings_count"`
	LastObsAt    *time.Time `json:"last_observation_at"`
	LastRatingAt *time.Time `json:"last_rating_at"`
}

const userStatCols = `u.id, u.name, COALESCE(u.email, ''), COALESCE(u.latitude, 0), COALESCE(u.longitude, 0), (u.latitude IS NOT NULL),
	u.timezone, u.locale, (u.password_hash IS NOT NULL),
	COALESCE((SELECT array_agg(provider ORDER BY provider) FROM user_oauth uo WHERE uo.user_id = u.id), ARRAY[]::text[]),
	COALESCE(u.password_hash, ''), u.api_token, u.notify_hour, u.webhook_url, u.birth_date::text, COALESCE(u.sun_sign, ''),
	u.created_at, u.updated_at,
	(SELECT count(*) FROM ratings r WHERE r.user_id = u.id),
	(SELECT max(observed_at) FROM observations o WHERE o.user_id = u.id),
	(SELECT max(rated_at) FROM ratings r WHERE r.user_id = u.id)`

func scanUserStat(row pgx.Row) (*UserStat, error) {
	var us UserStat
	dest := append(userScanDest(&us.User), &us.RatingsCount, &us.LastObsAt, &us.LastRatingAt)
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &us, nil
}

// ListUserStats — все пользователи с агрегатами (таблица админки).
func (s *Store) ListUserStats(ctx context.Context) ([]UserStat, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+userStatCols+` FROM users u ORDER BY u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UserStat, 0, 8)
	for rows.Next() {
		var us UserStat
		dest := append(userScanDest(&us.User), &us.RatingsCount, &us.LastObsAt, &us.LastRatingAt)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, us)
	}
	return out, rows.Err()
}

// UserStatByID — один пользователь с агрегатами (карточка админки).
func (s *Store) UserStatByID(ctx context.Context, id int64) (*UserStat, error) {
	return scanUserStat(s.pool.QueryRow(ctx,
		`SELECT `+userStatCols+` FROM users u WHERE u.id = $1`, id))
}

// DeleteUser — удаление пользователя; наблюдения и оценки уходят
// каскадом (FK ON DELETE CASCADE).
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
