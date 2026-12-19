package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"psp/internal/astro"
	"psp/internal/model"
	"psp/internal/source"
	"psp/internal/wellbeing"
)

// backfill.go — POST /api/v1/users/{id}/backfill?days=N
//
// Восполняет историю наблюдений прошедшими днями: Open-Meteo отдаёт
// до 92 дней модельных (ERA5) погоды и качества воздуха. Для каждого
// прошедшего дня, где снапшота ещё нет, пишется полноценный Conditions
// с индексом дня — обучающие пары «условия → оценка» набираются сразу,
// регрессия стартует осмысленно, не с нуля.

// userLocation — IANA-локация пользователя с мягким откатом на UTC.
func userLocation(tz string) *time.Location {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// localNoonUTC — полдень локального дня date, переведённый в UTC:
// снапшот backfill становится «на свой» день в таймсерии.
func localNoonUTC(date string, loc *time.Location) time.Time {
	t, err := time.ParseInLocation("2006-01-02T15:04", date+"T12:00", loc)
	if err != nil {
		return time.Now().UTC()
	}
	return t.UTC()
}

// pollenMap — сумма пыльцы дня в карте пыльцы (как в live-снапшотах).
func pollenMap(sum float64) map[string]float64 {
	if sum <= 0 {
		return nil
	}
	return map[string]float64{"daily_sum": sum}
}

func (s *Server) backfill(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	if !u.LocationSet {
		s.failUser(w, r, u, http.StatusBadRequest, "location_required")
		return
	}

	days := s.backfillDays(w, r, u)
	if days == 0 {
		return
	}
	dates, aqPartial, err := s.backfillCore(r.Context(), u, days)
	if err != nil {
		if errors.Is(err, errForecastSource) {
			s.failUser(w, r, u, http.StatusBadGateway, "forecast_failed")
		} else {
			s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":    id,
		"days":       days,
		"written":    len(dates),
		"dates":      dates,
		"aq_partial": aqPartial,
	})
}

// backfillDays — разбор и валидация ?days=N (0 = ошибка уже записана в w).
func (s *Server) backfillDays(w http.ResponseWriter, r *http.Request, u *model.User) int {
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		if n, perr := parseInt(v); perr == nil {
			days = n
		}
	}
	if days < 1 || days > s.cfg.BackfillMaxDays {
		s.failUser(w, r, u, http.StatusBadRequest, "days_range")
		return 0
	}
	return days
}

// backfillCore — заполнение истории прошлыми днями (общее для пользовательского
// и админского маршрутов). Возвращает записанные даты и признак «AQ недоступен».
func (s *Server) backfillCore(ctx context.Context, u *model.User, days int) ([]string, bool, error) {
	// какие локальные дни уже покрыты снапшотами — их не дублируем;
	// окно от начала местного дня (now-7d может быть позже полудня
	// снапшота backfill, и день бы задвоился)
	loc := userLocation(u.Timezone)
	day0 := time.Now().In(loc).AddDate(0, 0, -days)
	from := time.Date(day0.Year(), day0.Month(), day0.Day(), 0, 0, 0, 0, loc)
	existing, err := s.store.History(ctx, u.ID, from, time.Time{}, 1000)
	if err != nil {
		return nil, false, err
	}
	covered := make(map[string]bool, len(existing))
	for _, o := range existing {
		covered[o.ObservedAt.In(loc).Format("2006-01-02")] = true
	}

	// погода и качество воздуха за прошлые дни — параллельно
	var (
		wg         sync.WaitGroup
		weather    []source.DayWeather
		aqDays     []source.DayAQ
		wErr, aErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		weather, wErr = s.agg.FetchPastDays(ctx, u.Latitude, u.Longitude, days)
	}()
	go func() {
		defer wg.Done()
		aqDays, aErr = s.agg.FetchPastAQDays(ctx, u.Latitude, u.Longitude, days)
	}()
	wg.Wait()
	if wErr != nil {
		return nil, false, errForecastSource
	}
	// AQ мог не вернуться — это не фатально: снапшоты без блока качества
	// воздуха всё равно дают погодные признаки.
	aqByDay := make(map[string]source.DayAQ, len(aqDays))
	for _, d := range aqDays {
		aqByDay[d.Date] = d
	}

	var written []string
	for _, dw := range weather {
		if covered[dw.Date] {
			continue
		}
		conds := &model.Conditions{
			Location: &model.Location{Latitude: u.Latitude, Longitude: u.Longitude, Timezone: u.Timezone},
			Weather:  dw.Weather,
		}
		if a := aqByDay[dw.Date]; a.PM25 > 0 || a.EAQI > 0 || a.Pollen > 0 || len(a.PollenPeaks) > 0 || len(a.AirMeans) > 0 {
			conds.AirQuality = &model.AirQuality{
				Time:        dw.Date + "T12:00",
				PM25:        a.PM25,
				EuropeanAQI: a.EAQI,
				Pollen:      pollenMap(a.Pollen),
				PollenPeaks: a.PollenPeaks, AirMeans: a.AirMeans,
			}
		}
		conds.Astro = astro.Compute(localNoonUTC(dw.Date, loc))
		conds.DayIndex = wellbeing.DayQualityIndex(conds)

		payload, merr := json.Marshal(conds)
		if merr != nil {
			continue
		}
		observedAt := localNoonUTC(dw.Date, loc)
		if ierr := s.store.InsertObservationAt(ctx, u.ID, u.Latitude, u.Longitude, observedAt, payload); ierr != nil {
			logSnapshotErr(u.ID, ierr)
			continue
		}
		written = append(written, dw.Date)
	}
	if len(written) > 0 {
		s.featureCache.invalidate(u.ID)
	}
	return written, aErr != nil, nil
}
