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
	err := row.Scan(&u.ID, &u.Name, &u.Latitude, &u.Longitude, &u.Timezone, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) CreateUser(ctx context.Context, name string, lat, lon float64, tz string) (*model.User, error) {
	if tz == "" {
		tz = "auto"
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO users (name, latitude, longitude, timezone)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, name, latitude, longitude, timezone, created_at, updated_at`,
		name, lat, lon, tz)
	return scanUser(row)
}

func (s *Store) GetUser(ctx context.Context, id int64) (*model.User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, name, latitude, longitude, timezone, created_at, updated_at
		 FROM users WHERE id = $1`, id)
	return scanUser(row)
}

// UpdateUserGeo обновляет только переданные поля (nil — не трогать).
func (s *Store) UpdateUserGeo(ctx context.Context, id int64, name *string, lat, lon *float64, tz *string) (*model.User, error) {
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
	if tz != nil {
		cur.Timezone = *tz
	}
	row := s.pool.QueryRow(ctx,
		`UPDATE users SET name = $2, latitude = $3, longitude = $4, timezone = $5, updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, latitude, longitude, timezone, created_at, updated_at`,
		id, cur.Name, cur.Latitude, cur.Longitude, cur.Timezone)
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
