package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"psp/internal/model"
)

type diaryWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func saveDiary(ctx context.Context, db diaryWriter, id int64, date string, c model.Checklist) error {
	if !c.Consent || c.Symptoms == nil {
		return errors.New("incomplete checklist or missing consent")
	}
	_, err := db.Exec(ctx, `INSERT INTO symptom_diary(user_id,local_day,symptoms,circumstances,stress,fatigue,physical_activity,mood)
 VALUES ($1,$2,$3,coalesce($4::text[],'{}'),$5,$6,$7,$8)
 ON CONFLICT (user_id,local_day) DO UPDATE SET symptoms=excluded.symptoms,
 circumstances=excluded.circumstances,stress=excluded.stress,fatigue=excluded.fatigue,
 physical_activity=excluded.physical_activity,mood=excluded.mood,consent_at=now()`,
		id, date, c.Symptoms, c.Circumstances, c.Stress, c.Fatigue, c.PhysicalActivity, c.Mood)
	return err
}
func (s *Store) SaveDiary(ctx context.Context, id int64, date string, c model.Checklist) error {
	return saveDiary(ctx, s.pool, id, date, c)
}

func (s *Store) Diary(ctx context.Context, id int64, days int) ([]model.DiaryDay, error) {
	rows, err := s.pool.Query(ctx, `SELECT to_char(d.local_day,'YYYY-MM-DD'),
 to_char(d.consent_at AT TIME ZONE psp_observation_timezone(u.timezone),'YYYY-MM-DD'),d.symptoms,d.circumstances,
 d.stress,d.fatigue,d.physical_activity,d.mood
 FROM symptom_diary d JOIN users u ON d.user_id=u.id WHERE d.user_id=$1
 AND d.local_day BETWEEN (now() AT TIME ZONE psp_observation_timezone(u.timezone))::date-($2::int-1)
                     AND (now() AT TIME ZONE psp_observation_timezone(u.timezone))::date
 ORDER BY d.local_day`, id, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DiaryDay{}
	for rows.Next() {
		var d model.DiaryDay
		if err := rows.Scan(&d.Date, &d.Submitted, &d.Symptoms, &d.Circumstances,
			&d.Stress, &d.Fatigue, &d.PhysicalActivity, &d.Mood); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
func (s *Store) DeleteDiary(ctx context.Context, id int64, date string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM symptom_diary WHERE user_id=$1 AND ($2::text='' OR local_day=NULLIF($2::text,'')::date)`, id, date)
	return err
}
