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
	cur, err := s.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}

	name := cur.Name
	if p.Name != nil {
		name = *p.Name
	}

	var emailVal any
	if cur.Email != "" {
		emailVal = cur.Email
	}
	if p.Email != nil {
		emailVal = nil
		if *p.Email != "" {
			emailVal = normalizeEmail(*p.Email)
		}
	}

	var latVal, lonVal any
	if cur.LocationSet {
		latVal, lonVal = cur.Latitude, cur.Longitude
	}
	switch {
	case p.ClearLocation:
		latVal, lonVal = nil, nil
	case p.Latitude != nil && p.Longitude != nil:
		latVal, lonVal = *p.Latitude, *p.Longitude
	}

	tz := cur.Timezone
	if p.Timezone != nil && *p.Timezone != "" {
		tz = *p.Timezone
	}
	locale := cur.Locale
	if p.Locale != nil && *p.Locale != "" {
		locale = *p.Locale
	}

	var birthVal any
	if cur.BirthDate != nil {
		birthVal = *cur.BirthDate
	}
	sign := cur.SunSign
	if p.BirthDate != nil {
		if *p.BirthDate == "" {
			birthVal, sign = nil, ""
		} else {
			birthVal, sign = *p.BirthDate, p.SunSign
		}
	}

	var hourVal any
	if cur.NotifyHour != nil {
		hourVal = *cur.NotifyHour
	}
	if p.SetNotifyHour {
		hourVal = nil
		if p.NotifyHour != nil {
			hourVal = *p.NotifyHour
		}
	}

	var webhookVal any
	if cur.WebhookURL != nil {
		webhookVal = *cur.WebhookURL
	}
	if p.SetWebhook {
		webhookVal = nil
		if p.WebhookURL != nil {
			webhookVal = *p.WebhookURL
		}
	}

	row := s.pool.QueryRow(ctx,
		`UPDATE users
		 SET name = $2, email = $3, latitude = $4, longitude = $5, timezone = $6,
		     locale = $7, birth_date = $8, sun_sign = $9, notify_hour = $10,
		     webhook_url = $11, updated_at = now()
		 WHERE id = $1
		 RETURNING `+userCols,
		id, name, emailVal, latVal, lonVal, tz, locale, birthVal,
		sunSignOrNULL(sign), hourVal, webhookVal)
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
