package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

const omAQURL = "https://air-quality-api.open-meteo.com/v1/air-quality"

// FetchAirQuality — качество воздуха (CAMS) + пыльца (Европа, в сезон).
// past_days=1 даёт почасовую предысторию для вычисления динамики.
func (c *Client) FetchAirQuality(ctx context.Context, lat, lon float64) (*model.AirQuality, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			airQuery+
			"&past_days=1&forecast_days=2&timezone=auto",
		omAQURL, fnum(lat), fnum(lon))

	var r struct {
		Timezone         string    `json:"timezone"`
		UTCOffsetSeconds int       `json:"utc_offset_seconds"`
		Hourly           HourlyAir `json:"hourly"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, err
	}

	nowN := time.Now().UTC().Add(time.Duration(r.UTCOffsetSeconds) * time.Second)
	idx := nearestIdx(r.Hourly.Time, nowN, "2006-01-02T15:04")
	if idx < 0 || idx >= len(r.Hourly.Time) {
		return nil, fmt.Errorf("air quality: no hourly data")
	}

	aq := &model.AirQuality{
		Timezone:    r.Timezone,
		Time:        r.Hourly.Time[idx],
		PM25:        sample(r.Hourly.PM25, idx),
		PM10:        sample(r.Hourly.PM10, idx),
		EuropeanAQI: sample(r.Hourly.EuropeanAQI, idx),
		Ozone:       sample(r.Hourly.Ozone, idx),
		NO2:         sample(r.Hourly.NO2, idx),
		SO2:         sample(r.Hourly.SO2, idx),
		CO:          sample(r.Hourly.CO, idx),
		Dust:        sample(r.Hourly.Dust, idx),
	}

	// дневные агрегаты за сегодня — те же величины, что считает FetchAQForecast
	// на завтра: средние EAQI/PM2.5 и максимум суммы пыльцы за час. Индекс
	// качества дня опирается на них, а не на текущий час, иначе утренний
	// «чистый» срез резко расходится с прогнозом накануне.
	today := nowN.Format("2006-01-02")
	days, _ := r.Hourly.days()
	day := days[today]
	aq.PollenPeaks = day.PollenPeaks
	aq.AirMeans = day.AirMeans
	aq.DayEAQI, aq.DayPM25, aq.DayPollenMax = day.EAQI, day.PM25, day.Pollen

	// пыльца: включаем только ненулевые типы (вне сезона поле пустое)
	pollen := map[string]float64{
		"alder":   sample(r.Hourly.AlderPollen, idx),
		"birch":   sample(r.Hourly.BirchPollen, idx),
		"grass":   sample(r.Hourly.GrassPollen, idx),
		"ragweed": sample(r.Hourly.RagweedPollen, idx),
		"mugwort": sample(r.Hourly.MugwortPollen, idx),
		"olive":   sample(r.Hourly.OlivePollen, idx),
	}
	for k, v := range pollen {
		if v == 0 {
			delete(pollen, k)
		}
	}
	if len(pollen) > 0 {
		aq.Pollen = pollen
	}
	return aq, nil
}
