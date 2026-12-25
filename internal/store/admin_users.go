package store

import (
	"context"

	"psp/internal/model"
)

// admin_users.go — SQL для новых admin-эндпоинтов (docs/admin-upgrade-contract.md):
// частичное редактирование пользователя (PATCH /api/v1/admin/users/{id})
// и удаление оценки (DELETE /api/v1/admin/users/{id}/ratings/{ratingID}).

// AdminUserPatch — изменения профиля из PATCH /api/v1/admin/users/{id}.
//
// Указатель nil у «обычных» полей означает «не трогать»; для полей, которые
// можно очистить, пустая строка/специальный флаг означают очистку:
//   - Email: nil — не трогать; *"" — очистить (NULL); иначе установить.
//   - BirthDate: nil — не трогать; *"" — очистить (NULL, SunSign тоже);
//     иначе установить и пересчитать SunSign.
//   - ClearLocation: очистить локацию (lat/lon NULL, location_set=false,
//     Timezone обычно "UTC"); иначе Latitude+Longitude (если заданы) — новая
//     точка, Timezone — пересчитанная зона.
//   - SetNotifyHour: false — не трогать notify_hour; true — установить
//     NotifyHour (nil — выключить). Аналогично SetWebhook/WebhookURL.
type AdminUserPatch struct {
	Name          *string
	Email         *string
	Locale        *string
	Latitude      *float64
	Longitude     *float64
	ClearLocation bool
	Timezone      *string
	BirthDate     *string
	SunSign       string
	SetNotifyHour bool
	NotifyHour    *int
	SetWebhook    bool
	WebhookURL    *string
}

// UpdateUserAdmin применяет PATCH администратора одним UPDATE:
// незатронутые поля сохраняют текущие значения, поэтому промежуточного
// состояния «часть изменений применена» не бывает. ErrNotFound, если
// пользователя нет; ErrEmailTaken при занятом email (unique index).
func (s *Store) UpdateUserAdmin(ctx context.Context, id int64, p AdminUserPatch) (*model.User, error) {
	var email *string
	if p.Email != nil {
		normalized := normalizeEmail(*p.Email)
		email = &normalized
	}
	var lat, lon *float64
	if p.Latitude != nil && p.Longitude != nil {
		lat, lon = p.Latitude, p.Longitude
	}
	row := s.pool.QueryRow(ctx,
		`UPDATE users
		 SET name = COALESCE($2, name),
		     email = CASE WHEN $3::text IS NULL THEN email ELSE NULLIF($3, '') END,
		     latitude = CASE WHEN $4 THEN NULL ELSE COALESCE($5, latitude) END,
		     longitude = CASE WHEN $4 THEN NULL ELSE COALESCE($6, longitude) END,
		     timezone = COALESCE(NULLIF($7, ''), timezone),
		     locale = COALESCE(NULLIF($8, ''), locale),
		     birth_date = CASE WHEN $9::text IS NULL THEN birth_date ELSE NULLIF($9, '')::date END,
		     sun_sign = CASE WHEN $9 IS NULL THEN sun_sign WHEN $9 = '' THEN NULL ELSE $10 END,
		     notify_hour = CASE WHEN $11 THEN $12 ELSE notify_hour END,
		     webhook_url = CASE WHEN $13 THEN $14 ELSE webhook_url END,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+userCols,
		id, p.Name, email, p.ClearLocation, lat, lon,
		p.Timezone, p.Locale, p.BirthDate, sunSignOrNULL(p.SunSign),
		p.SetNotifyHour, p.NotifyHour, p.SetWebhook, p.WebhookURL)
	u, err := scanUser(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrEmailTaken
		}
		return nil, err
	}
	return u, nil
}

// DeleteRating удаляет оценку пользователя по id. Оценка принадлежит
// пользователю: чужая или несуществующая → ErrNotFound.
func (s *Store) DeleteRating(ctx context.Context, userID, ratingID int64) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM ratings WHERE id = $1 AND user_id = $2`, ratingID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
