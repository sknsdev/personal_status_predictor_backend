package api

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"time"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

// RunObservationMaintenance сворачивает локальные дни и удаляет старые снимки.
func (s *Server) RunObservationMaintenance(ctx context.Context, tick time.Duration) {
	if tick <= 0 {
		return
	}
	s.rollupPass(ctx)
	rollupTicker := time.NewTicker(tick)
	defer rollupTicker.Stop()

	var pruneTicks <-chan time.Time
	if s.cfg.RetentionDays > 0 {
		s.pruneObservations(ctx)
		pruneTicker := time.NewTicker(24 * time.Hour)
		defer pruneTicker.Stop()
		pruneTicks = pruneTicker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-rollupTicker.C:
			s.rollupPass(ctx)
		case <-pruneTicks:
			s.pruneObservations(ctx)
		}
	}
}

func (s *Server) pruneObservations(ctx context.Context) {
	n, err := s.store.PruneObservations(ctx, s.cfg.RetentionDays)
	if err != nil {
		log.Printf("retention: %v", err)
	} else if n > 0 {
		log.Printf("retention: pruned %d stale observations", n)
	}
}

// rollupPass читает постоянную очередь дат, в том числе даты исторических снимков.
func (s *Server) rollupPass(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("rollup: panic: %v", rec)
		}
	}()

	pending, err := s.store.PendingRollupDays(ctx)
	if err != nil {
		log.Printf("rollup: pending days: %v", err)
		return
	}
	var written int
	for _, day := range pending {
		if ctx.Err() != nil {
			return
		}
		date := day.LocalDay.Format(time.DateOnly)
		changed, err := s.store.RollupPendingDay(ctx, day, func(obs []store.Observation) store.DayRollup {
			return aggregateDay(day.UserID, date, obs)
		})
		if err != nil {
			log.Printf("rollup: user %d day %s: %v", day.UserID, date, err)
			continue
		}
		if changed {
			written++
		}
	}
	if len(pending) > 0 {
		log.Printf("rollup: pass done: pending=%d changed=%d", len(pending), written)
	}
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
