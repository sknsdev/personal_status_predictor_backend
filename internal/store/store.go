package store

import (
	"context"
	"embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"psp/internal/model"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var ErrNotFound = errors.New("not found")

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

// Migrate применяет все SQL-файлы из migrations/ по порядку имени.
// Скрипты идемпотентны (IF NOT EXISTS), отдельная таблица миграций не нужна.
func (s *Store) Migrate(ctx context.Context) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx, string(sql)); err != nil {
			return err
		}
	}
	return nil
}

func scanUser(row pgx.Row) (*model.User, error) {
	var u model.User
	err := row.Scan(&u.ID, &u.Name, &u.Latitude, &u.Longitude, &u.Timezone, &u.Locale, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) CreateUser(ctx context.Context, name string, lat, lon float64, tz, locale string) (*model.User, error) {
	if tz == "" {
		tz = "UTC"
	}
	if locale == "" {
		locale = "en"
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO users (name, latitude, longitude, timezone, locale)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, name, latitude, longitude, timezone, locale, created_at, updated_at`,
		name, lat, lon, tz, locale)
	return scanUser(row)
}

func (s *Store) GetUser(ctx context.Context, id int64) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, name, latitude, longitude, timezone, locale, created_at, updated_at
		 FROM users WHERE id = $1`, id)
	return scanUser(row)
}

// ListUsers — все пользователи (для фонового снапшотинга).
func (s *Store) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, latitude, longitude, timezone, locale, created_at, updated_at
		 FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.User, 0, 8)
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.ID, &u.Name, &u.Latitude, &u.Longitude, &u.Timezone, &u.Locale, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdateUser обновляет только переданные поля (nil — не трогать).
func (s *Store) UpdateUser(ctx context.Context, id int64, name *string, lat, lon *float64, tz, locale *string) (*model.User, error) {
	cur, err := s.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil {
		cur.Name = *name
	}
	if lat != nil {
		cur.Latitude = *lat
	}
	if lon != nil {
		cur.Longitude = *lon
	}
	if tz != nil && *tz != "" {
		cur.Timezone = *tz
	}
	if locale != nil && *locale != "" {
		cur.Locale = *locale
	}
	row := s.pool.QueryRow(ctx,
		`UPDATE users SET name = $2, latitude = $3, longitude = $4, timezone = $5, locale = $6, updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, latitude, longitude, timezone, locale, created_at, updated_at`,
		id, cur.Name, cur.Latitude, cur.Longitude, cur.Timezone, cur.Locale)
	return scanUser(row)
}

func (s *Store) InsertObservation(ctx context.Context, userID int64, lat, lon float64, payload []byte) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO observations (user_id, latitude, longitude, payload) VALUES ($1, $2, $3, $4)`,
		userID, lat, lon, payload)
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

// ---- самооценки самочувствия ----

func scanRating(row pgx.Row) (*model.Rating, error) {
	var rt model.Rating
	var ratedOn time.Time
	err := row.Scan(&rt.ID, &rt.UserID, &rt.Value, &rt.Note, &rt.RatedAt, &ratedOn)
	if err != nil {
		return nil, err
	}
	rt.RatedOn = ratedOn.Format("2006-01-02")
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

// UpsertRating — оценка самочувствия за местный день: повторная за тот же
// день перезаписывает предыдущую (UNIQUE(user_id, rated_on)).
func (s *Store) UpsertRating(ctx context.Context, userID int64, value int, note string, ratedAt time.Time, tz string) (*model.Rating, error) {
	ratedOn := dayInLocation(ratedAt, tz)
	row := s.pool.QueryRow(ctx,
		`INSERT INTO ratings (user_id, value, note, rated_at, rated_on)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (user_id, rated_on)
		 DO UPDATE SET value = EXCLUDED.value, note = EXCLUDED.note, rated_at = EXCLUDED.rated_at
		 RETURNING id, user_id, value, note, rated_at, rated_on`,
		userID, value, note, ratedAt, ratedOn)
	rt, err := scanRating(row)
	if err != nil {
		return nil, err
	}
	return rt, nil
}

// ListRatings — оценки пользователя, свежие первыми.
func (s *Store) ListRatings(ctx context.Context, userID int64, limit int) ([]model.Rating, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, value, note, rated_at, rated_on
		 FROM ratings WHERE user_id = $1
		 ORDER BY rated_at DESC
		 LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Rating, 0, limit)
	for rows.Next() {
		var rt model.Rating
		var ratedOn time.Time
		if err := rows.Scan(&rt.ID, &rt.UserID, &rt.Value, &rt.Note, &rt.RatedAt, &ratedOn); err != nil {
			return nil, err
		}
		rt.RatedOn = ratedOn.Format("2006-01-02")
		out = append(out, rt)
	}
	return out, rows.Err()
}

// TrainSample — оценка + ближайший снапшот условий (обучающая пара).
type TrainSample struct {
	Value   int
	Payload []byte // JSON Conditions
}

// TrainingSamples — все обучающие пары пользователя: каждая оценка
// соединяется с ближайшим (±24 ч) снапшотом условий из observations.
func (s *Store) TrainingSamples(ctx context.Context, userID int64) ([]TrainSample, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.value, obs.payload
		 FROM ratings r
		 JOIN LATERAL (
		     SELECT o.payload
		     FROM observations o
		     WHERE o.user_id = r.user_id
		       AND o.observed_at BETWEEN r.rated_at - interval '24 hours'
		                              AND r.rated_at + interval '24 hours'
		     ORDER BY abs(extract(epoch FROM (o.observed_at - r.rated_at)))
		     LIMIT 1
		 ) obs ON true
		 WHERE r.user_id = $1
		 ORDER BY r.rated_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TrainSample, 0, 8)
	for rows.Next() {
		var smp TrainSample
		if err := rows.Scan(&smp.Value, &smp.Payload); err != nil {
			return nil, err
		}
		out = append(out, smp)
	}
	return out, rows.Err()
}
