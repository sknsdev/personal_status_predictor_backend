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
			"&hourly=pm10,pm2_5,carbon_monoxide,nitrogen_dioxide,sulphur_dioxide,ozone,dust,european_aqi,"+
			"alder_pollen,birch_pollen,grass_pollen,ragweed_pollen"+
			"&past_days=1&forecast_days=2&timezone=auto",
		omAQURL, fnum(lat), fnum(lon))

	var r struct {
		UTCOffsetSeconds int `json:"utc_offset_seconds"`
		Hourly           struct {
			Time          []string  `json:"time"`
			PM10          []float64 `json:"pm10"`
			PM25          []float64 `json:"pm2_5"`
			CO            []float64 `json:"carbon_monoxide"`
			NO2           []float64 `json:"nitrogen_dioxide"`
			SO2           []float64 `json:"sulphur_dioxide"`
			Ozone         []float64 `json:"ozone"`
			Dust          []float64 `json:"dust"`
			EuropeanAQI   []float64 `json:"european_aqi"`
			AlderPollen   []float64 `json:"alder_pollen"`
			BirchPollen   []float64 `json:"birch_pollen"`
			GrassPollen   []float64 `json:"grass_pollen"`
			RagweedPollen []float64 `json:"ragweed_pollen"`
		} `json:"hourly"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, err
	}

	nowN := time.Now().UTC().Add(time.Duration(r.UTCOffsetSeconds) * time.Second)
	idx := nearestIdx(r.Hourly.Time, nowN, "2006-01-02T15:04")
	if idx < 0 || idx >= len(r.Hourly.Time) {
		return nil, fmt.Errorf("air quality: no hourly data")
	}

	at := func(s []float64) float64 {
		if idx < len(s) {
			return s[idx]
		}
		return 0
	}

	aq := &model.AirQuality{
		Time:        r.Hourly.Time[idx],
		PM25:        at(r.Hourly.PM25),
		PM10:        at(r.Hourly.PM10),
		EuropeanAQI: at(r.Hourly.EuropeanAQI),
		Ozone:       at(r.Hourly.Ozone),
		NO2:         at(r.Hourly.NO2),
		SO2:         at(r.Hourly.SO2),
		CO:          at(r.Hourly.CO),
		Dust:        at(r.Hourly.Dust),
	}

	// дневные агрегаты за сегодня — те же величины, что считает FetchAQForecast
	// на завтра: средние EAQI/PM2.5 и максимум суммы пыльцы за час. Индекс
	// качества дня опирается на них, а не на текущий час, иначе утренний
	// «чистый» срез резко расходится с прогнозом накануне.
	today := nowN.Format("2006-01-02")
	var (
		dayEAQISum, dayPM25Sum, dayPollenMax float64
		dayN                                 int
	)
	for i, ts := range r.Hourly.Time {
		if len(ts) < 10 || ts[:10] != today {
			continue
		}
		dayN++
		dayEAQISum += atOr(r.Hourly.EuropeanAQI, i)
		dayPM25Sum += atOr(r.Hourly.PM25, i)
		pollen := atOr(r.Hourly.AlderPollen, i) + atOr(r.Hourly.BirchPollen, i) +
			atOr(r.Hourly.GrassPollen, i) + atOr(r.Hourly.RagweedPollen, i)
		if pollen > dayPollenMax {
			dayPollenMax = pollen
		}
	}
	if dayN > 0 {
		aq.DayEAQI = dayEAQISum / float64(dayN)
		aq.DayPM25 = dayPM25Sum / float64(dayN)
		aq.DayPollenMax = dayPollenMax
	}

	// пыльца: включаем только ненулевые типы (вне сезона поле пустое)
	pollen := map[string]float64{
		"alder":   at(r.Hourly.AlderPollen),
		"birch":   at(r.Hourly.BirchPollen),
		"grass":   at(r.Hourly.GrassPollen),
		"ragweed": at(r.Hourly.RagweedPollen),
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
