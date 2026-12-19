package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"sort"
	"time"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

// rollup.go — дневные rollup-агрегаты условий (таблица day_conditions).
//
// Снапшоты наблюдений (каждые ~20 минут) сворачиваются в одну строку на
// локальный день пользователя: средние/min/max/суммы по блокам Conditions
// и индекс качества дня, посчитанный из этих агрегатов. Это «дневной ключ»
// персональных норм: оценки ссылаются на день (ratings.rated_for), а не на
// ближайший снапшот ±6 ч, а retention сырых observations таблицу не трогает.
//
// Первый проход при старте — backfill всей истории (до первого prune-тика),
// дальше — инкрементально от водяного знака с запасом назад: неполный
// текущий день каждый тик пересчитывается целиком.

// rollupWindowSlack — насколько раньше водяного знака начинается окно
// пересчёта: чуть больше суток, чтобы захватить целиком локальный день,
// к которому тянется хвост истории (плюс сдвиг таймзоны пользователя).
const rollupWindowSlack = 26 * time.Hour

// RunDailyRollup — фоновый свёртыватель дневных агрегатов.
// Каждый тик обрабатывает пользователей со свежими снапшотами; водяной
// знак хранится в памяти сервера и стартует с нуля → первый проход
// пересчитывает ВСЕ дни всех пользователей с наблюдениями (backfill).
func (s *Server) RunDailyRollup(ctx context.Context, tick time.Duration) {
	if tick <= 0 {
		return
	}
	// первый проход сразу при старте — не ждём первого тика
	s.rollupPass(ctx)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.rollupPass(ctx)
		}
	}
}

// rollupPass — один проход свёртки. Паника прохода не убивает тикер.
func (s *Server) rollupPass(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("rollup: panic: %v", rec)
		}
	}()

	start := time.Now().UTC()
	s.rollupMu.Lock()
	mark := s.rollupMark
	s.rollupMu.Unlock()
	backfill := mark.IsZero()

	// кого пересчитывать: при backfill — все с наблюдениями,
	// дальше — только те, у кого есть снапшоты с прошлого прохода
	users, err := s.store.UsersWithObservations(ctx, mark)
	if err != nil {
		log.Printf("rollup: users: %v", err)
		return
	}

	// окно снапшотов: при backfill — вся история, иначе хвост за водяным
	// знаком — неполные дни пересчитываются целиком каждый тик
	winFrom := time.Time{}
	if !backfill {
		winFrom = mark.Add(-rollupWindowSlack)
	}

	var days, written int
	for _, uid := range users {
		if ctx.Err() != nil {
			return
		}
		d, w := s.rollupUser(ctx, uid, winFrom, start)
		days += d
		written += w
	}

	// водяной знак: не раньше начала прохода (вставленное во время прохода
	// увидим в следующий раз) и не позже самого свежего снапшота
	newMark := start
	if mx, merr := s.store.MaxObservedAt(ctx); merr == nil && mx.After(newMark) {
		newMark = mx
	}
	s.rollupMu.Lock()
	s.rollupMark = newMark
	s.rollupMu.Unlock()

	if backfill || days > 0 {
		mode := "incremental"
		if backfill {
			mode = "backfill"
		}
		log.Printf("rollup: pass done (%s): users=%d days=%d changed=%d", mode, len(users), days, written)
	}
}

// rollupUser — свернуть снапшоты одного пользователя в окне [winFrom, now)
// по его локальным дням. Возвращает (дней посчитано, дней записано).
// Неизменённые дни не трогают БД и лог (сравнение с записанным rollup).
func (s *Server) rollupUser(ctx context.Context, userID int64, winFrom, now time.Time) (days, written int) {
	u, err := s.store.GetUser(ctx, userID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("rollup: user %d: %v", userID, err)
		}
		return 0, 0
	}
	// Первый день окна тоже пересчитываем целиком, иначе пропадут утренние наблюдения.
	loc := userLocation(u.Timezone)
	if !winFrom.IsZero() {
		d := winFrom.In(loc)
		winFrom = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
	}
	obs, err := s.store.ObservationsRange(ctx, userID, winFrom, now)
	if err != nil {
		log.Printf("rollup: user %d observations: %v", userID, err)
		return 0, 0
	}
	if len(obs) == 0 {
		return 0, 0
	}

	byDay := groupByLocalDay(obs, loc)
	dayList := make([]string, 0, len(byDay))
	for d := range byDay {
		dayList = append(dayList, d)
	}
	sort.Strings(dayList)

	// уже записанные дни — пропускаем пересчёт неизменённых
	existing := make(map[string]store.DayRollup, len(dayList))
	since := ""
	if !winFrom.IsZero() {
		since = winFrom.In(loc).Format("2006-01-02")
	}
	if list, lerr := s.store.DayRollups(ctx, userID, since); lerr == nil {
		for _, r := range list {
			existing[r.LocalDay] = r
		}
	} else {
		log.Printf("rollup: user %d existing days: %v", userID, lerr)
	}

	for _, day := range dayList {
		r := aggregateDay(userID, day, byDay[day])
		days++
		if prev, ok := existing[day]; ok && rollupEqual(prev, r) {
			continue
		}
		if uerr := s.store.UpsertDayRollup(ctx, r); uerr != nil {
			log.Printf("rollup: user %d day %s: %v", userID, day, uerr)
			continue
		}
		written++
		idx := -1
		if r.DayIndex != nil {
			idx = *r.DayIndex
		}
		log.Printf("rollup: user %d day %s (n=%d, idx=%d)", userID, day, r.NObs, idx)
	}
	return days, written
}

// groupByLocalDay — снапшоты по календарным дням в таймзоне пользователя.
// Снапшоты идут по возрастанию времени — порядок внутри дня сохраняется.
func groupByLocalDay(obs []store.Observation, loc *time.Location) map[string][]store.Observation {
	byDay := make(map[string][]store.Observation)
	for _, o := range obs {
		d := o.ObservedAt.In(loc).Format("2006-01-02")
		byDay[d] = append(byDay[d], o)
	}
	return byDay
}

// aggregateDay — чистая свёртка снапшотов одного локального дня в DayRollup.
//
// Точечные блоки усредняются (температура, влажность, давление, EAQI,
// PM2.5), экстремумы берутся по снапшотам и расширяются дневными min/max
// из самих снапшотов (день backfill с единственным полуденным снапшотом всё
// равно знает истинные крайности дня), максимум — по UV/ветру/пыльце/Kp.
// Осадки: live-снапшот несёт осадки за предыдущий час, при каденции
// 20 минут одна и та же вода считалась бы трижды — значение учитывается
// не чаще раза в час. n_obs — все снапшоты дня. Нулевой агрегат =
// «блока нет» (конвенция coreVals wellbeing).
func aggregateDay(userID int64, localDay string, obs []store.Observation) store.DayRollup {
	r := store.DayRollup{UserID: userID, LocalDay: localDay, NObs: len(obs)}

	var (
		tempSum, humSum, presSum, eaqiSum, pmSum    float64
		nTemp, nHum, nPres, nEAQI, nPM, nUsed       int
		tempMin, tempMax, presMin, presMax          float64
		daylightSec                                 float64
		lastPrecip                                  time.Time
		dailyHumidity, dailyRain, dailyAQI, dailyPM float64
		daylightKnown                               bool
		stormMax                                    int
		exposure                                    *model.Exposure
		climate                                     *model.ClimateNormals
	)
	for _, o := range obs {
		var c model.Conditions
		if json.Unmarshal(o.Payload, &c) != nil {
			continue // битый снапшот не портит агрегат
		}
		nUsed++
		if w := c.Weather; w != nil {
			if w.Exposure != nil {
				exposure = w.Exposure
			}
			nTemp++
			tempSum += w.Temperature
			if nTemp == 1 {
				tempMin, tempMax = w.Temperature, w.Temperature
			} else {
				tempMin = min(tempMin, w.Temperature)
				tempMax = max(tempMax, w.Temperature)
			}
			if w.PressureMSL > 0 {
				if presMin == 0 {
					presMin = w.PressureMSL
				}
				presMin = min(presMin, w.PressureMSL)
				presMax = max(presMax, w.PressureMSL)
				nPres++
				presSum += w.PressureMSL
			}
			// дневные крайности из ответа источника расширяют точки
			if w.TempMin != 0 {
				tempMin = min(tempMin, w.TempMin)
			}
			if w.TempMax != 0 {
				tempMax = max(tempMax, w.TempMax)
			}
			if w.PressureMinMSL > 0 && (presMin == 0 || w.PressureMinMSL < presMin) {
				presMin = w.PressureMinMSL
			}
			presMax = max(presMax, w.PressureMaxMSL)
			if w.Humidity > 0 {
				nHum++
				humSum += w.Humidity
			}
			// Снимки идут по времени. Суточные суммы и средние обновляются,
			// повторный запрос не добавляет осадки второй раз.
			if w.HumidityMean > 0 {
				dailyHumidity = w.HumidityMean
			}
			if w.PrecipSum > 0 {
				dailyRain = w.PrecipSum
			}
			r.UVMax = max(r.UVMax, w.UVIndex, w.UVMax)
			r.WindMax = max(r.WindMax, w.WindSpeed, w.WindMax)
			daylightKnown = daylightKnown || w.DaylightKnown
			daylightSec = max(daylightSec, w.DaylightSeconds)
			if w.Precipitation > 0 {
				// значение покрывает предыдущий час — не чаще раза в час
				if lastPrecip.IsZero() || o.ObservedAt.Sub(lastPrecip) >= 55*time.Minute {
					r.PrecipSum += w.Precipitation
					lastPrecip = o.ObservedAt
				}
			}
		}
		if aq := c.AirQuality; aq != nil {
			if aq.DayEAQI > 0 {
				dailyAQI = aq.DayEAQI
			}
			if aq.DayPM25 > 0 {
				dailyPM = aq.DayPM25
			}
			r.PollenMax = max(r.PollenMax, aq.DayPollenMax)
			nEAQI++
			eaqiSum += aq.EuropeanAQI
			nPM++
			pmSum += aq.PM25
			if len(aq.Pollen) > 0 {
				sum := 0.0
				for _, v := range aq.Pollen {
					sum += v
				}
				r.PollenMax = max(r.PollenMax, sum)
			}
		}
		if sw := c.SpaceWeather; sw != nil {
			stormMax = max(stormMax, wellbeing.ObservedStorm(sw))
			// эффективный Kp снапшота — как в wellbeing.DayQualityIndex:
			// балл ИПГ, если SWPC не выше
			kp := 0.0
			if sw.IPG != nil {
				kp = float64(sw.IPG.Magnetic.Kp)
			}
			if sw.KpLatest != nil {
				kp = max(kp, sw.KpLatest.Kp)
			}
			r.KpMax = max(r.KpMax, kp)
		}
		if c.Climate != nil {
			climate = c.Climate // норма месяца — константа дня, берём последнюю
		}
	}

	if nTemp > 0 {
		r.TempMean = tempSum / float64(nTemp)
		r.TempMin, r.TempMax = tempMin, tempMax
	}
	if nPres > 0 {
		r.PressureMean = presSum / float64(nPres)
	}
	if presMin > 0 && presMax >= presMin {
		r.PressureMin, r.PressureMax = presMin, presMax
	}
	if nHum > 0 {
		r.HumidityMean = humSum / float64(nHum)
	}
	if nEAQI > 0 {
		r.EAQIMean = eaqiSum / float64(nEAQI)
	}
	if nPM > 0 {
		r.PM25Mean = pmSum / float64(nPM)
	}
	if dailyHumidity > 0 {
		r.HumidityMean = dailyHumidity
	}
	if dailyRain > 0 {
		r.PrecipSum = dailyRain
	}
	if dailyAQI > 0 {
		r.EAQIMean = dailyAQI
	}
	if dailyPM > 0 {
		r.PM25Mean = dailyPM
	}
	if daylightSec > 0 {
		r.DaylightH = daylightSec / 3600
	}

	// индекс качества дня — из синтезированных условий. Дню без единого
	// читаемого снапшота или без погодного блока индекс не положен:
	// нулевые «неизвестные» породили бы выдуманные штрафы.
	if nUsed > 0 && nTemp > 0 {
		if di := dayIndexFromRollup(&r, climate, daylightKnown, exposure, stormMax); di != nil {
			v := int(math.Round(di.Score))
			r.DayIndex = &v
		}
	}
	return r
}

// dayIndexFromRollup — синтез model.Conditions из дневных агрегатов и
// индекс качества этого дня (wellbeing.DayQualityIndex). Нулевые агрегаты
// = «блока не было»: блок опускается, чтобы не штрафовать за выдуманные
// нулевые градусы/давление. PressureTrend — половина внутрисуточного
// размаха давления (та же метрика изменчивости, что в ForecastDayIndex).
func dayIndexFromRollup(r *store.DayRollup, climate *model.ClimateNormals, daylightKnown bool, exposure *model.Exposure, stormMax int) *model.DayIndex {
	var w *model.Weather
	if daylightKnown || r.PressureMin > 0 || r.TempMean != 0 || r.TempMin != 0 || r.TempMax != 0 ||
		r.PressureMean != 0 || r.HumidityMean != 0 || r.UVMax != 0 ||
		r.WindMax != 0 || r.PrecipSum != 0 || r.DaylightH != 0 {
		w = &model.Weather{Exposure: exposure,
			Temperature:     r.TempMean,
			TempMin:         r.TempMin,
			TempMax:         r.TempMax,
			Humidity:        r.HumidityMean,
			HumidityMean:    r.HumidityMean,
			WindSpeed:       r.WindMax,
			WindMax:         r.WindMax,
			Precipitation:   r.PrecipSum,
			PrecipSum:       r.PrecipSum,
			PressureMSL:     r.PressureMean,
			PressureMinMSL:  r.PressureMin,
			PressureMaxMSL:  r.PressureMax,
			DaylightKnown:   daylightKnown,
			UVIndex:         r.UVMax,
			UVMax:           r.UVMax,
			DaylightSeconds: r.DaylightH * 3600,
		}
	}
	var aq *model.AirQuality
	if r.EAQIMean > 0 || r.PM25Mean > 0 || r.PollenMax > 0 {
		aq = &model.AirQuality{EuropeanAQI: r.EAQIMean, PM25: r.PM25Mean}
		if r.PollenMax > 0 {
			// сумма значений карты = дневной максимум пыльцы
			aq.Pollen = map[string]float64{"day_max": r.PollenMax}
		}
	}
	sw := &model.SpaceWeather{Scales: &model.NOAAScales{Magnetic: stormMax}}
	return wellbeing.DayQualityIndex(&model.Conditions{
		Weather:      w,
		AirQuality:   aq,
		SpaceWeather: sw,
		Climate:      climate,
	})
}

// rollupEqual — одинаков ли записанный день свежепосчитанному:
// пропуск неизменённых дней — тихий лог и меньше записей в БД.
func rollupEqual(a, b store.DayRollup) bool {
	if a.UserID != b.UserID || a.LocalDay != b.LocalDay || a.NObs != b.NObs {
		return false
	}
	for _, f := range [][2]float64{
		{a.TempMean, b.TempMean}, {a.TempMin, b.TempMin}, {a.TempMax, b.TempMax},
		{a.PressureMean, b.PressureMean}, {a.PressureMin, b.PressureMin}, {a.PressureMax, b.PressureMax},
		{a.HumidityMean, b.HumidityMean}, {a.UVMax, b.UVMax}, {a.WindMax, b.WindMax},
		{a.PrecipSum, b.PrecipSum}, {a.EAQIMean, b.EAQIMean}, {a.PM25Mean, b.PM25Mean},
		{a.PollenMax, b.PollenMax}, {a.KpMax, b.KpMax}, {a.DaylightH, b.DaylightH},
	} {
		if f[0] != f[1] {
			return false
		}
	}
	if (a.DayIndex == nil) != (b.DayIndex == nil) {
		return false
	}
	return a.DayIndex == nil || *a.DayIndex == *b.DayIndex
}
