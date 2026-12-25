package wellbeing

import (
	"math"

	"psp/internal/model"
)

const neutralKp = 2.0

// minRegressionSamples — минимум пар «условия → оценка» для личной регрессии;
// до него (и до minValidatedSamples) предсказание деградирует к среднему
// со сдвигом по индексу.
const minRegressionSamples = 5

// minValidatedSamples — минимум пар для ridge-регрессии с честной hold-out
// валидацией; на меньшей выборке регрессия не проверяема и выучивает шум
// (см. Predict).
const minValidatedSamples = 12

// ridgeLambda — сила гребневой регуляризации (в масштабированных признаках).
const ridgeLambda = 2.0

// FeatureNames — порядок признаков в векторе модели (bias первый).

var FeatureNames = []string{
	"bias", "day_index", "temp_mean", "pressure_dev", "precip",
	"wind", "uv", "daylight", "eaqi", "pm2_5", "pollen", "kp",
	"temperature_change", "rain_hours", "gusts", "pressure_trend",
}

// scaleFeatures — общий вектор признаков (порядок = FeatureNames).
// Масштабы подобраны так, чтобы типичные значения были порядка единицы.
func scaleFeatures(idx, tempMean, pressureMSL, precip, wind, uv, daylightH, eaqi, pm25, pollen, kp,
	change, rain, gust, trend float64) []float64 {
	return []float64{
		1,
		idx / 20,
		tempMean / 15,
		(pressureMSL - 1013) / 10,
		precip / 2,
		wind / 20,
		uv / 5,
		daylightH / 6,
		eaqi / 50,
		pm25 / 30,
		pollen / 100,
		kp / 5,
		change / 10,
		rain / 8,
		gust / 50,
		trend / 5,
	}
}

// Один набор дополнительных признаков для обучения и прогноза.
func exposureFeatures(e *model.Exposure) (change, rain, gust, trend float64) {
	if e == nil {
		return
	}
	return e.TempChange, e.RainHours, e.Gust, e.Pressure[0]
}

// FeaturesFromConditions — вектор признаков из снапшота условий (обучающая пара).
func FeaturesFromConditions(c *model.Conditions) []float64 {
	di := DayQualityIndex(c)
	if di == nil {
		return scaleFeatures(50, 15, 1013, 0, 10, 3, 12, 20, 10, 0, neutralKp, 0, 0, 0, 0)
	}
	idx := di.Score
	var exposure *model.Exposure
	tempMean, pressure, precip, wind, uv, daylightH := 15., 1013., 0., 0., 0., 12.
	if c.Weather != nil {
		w := c.Weather
		tempMean = w.Temperature
		if w.TempMax != 0 || w.TempMin != 0 {
			tempMean = (w.TempMax + w.TempMin) / 2
		}
		if w.PressureMSL > 0 {
			pressure = w.PressureMSL
		}
		if w.PressureMinMSL != 0 && w.PressureMaxMSL != 0 {
			pressure = (w.PressureMinMSL + w.PressureMaxMSL) / 2
		}
		precip = w.Precipitation
		if w.PrecipSum > 0 {
			precip = w.PrecipSum
		}
		wind = w.WindSpeed
		if w.WindMax > 0 {
			wind = w.WindMax
		}
		uv = w.UVIndex
		if w.UVMax > 0 {
			uv = w.UVMax
		}
		exposure = w.Exposure
		if w.DaylightKnown || w.DaylightSeconds > 0 {
			daylightH = w.DaylightSeconds / 3600
		}
	}
	var eaqi, pm25, pollen float64
	if c.AirQuality != nil {
		eaqi = c.AirQuality.EuropeanAQI
		pm25 = c.AirQuality.PM25
		for _, p := range c.AirQuality.Pollen {
			pollen += p
		}
		if c.AirQuality.DayEAQI > 0 {
			eaqi = c.AirQuality.DayEAQI
		}
		if c.AirQuality.DayPM25 > 0 {
			pm25 = c.AirQuality.DayPM25
		}
		if c.AirQuality.DayPollenMax > 0 {
			pollen = c.AirQuality.DayPollenMax
		}
	}
	var kp float64
	if c.SpaceWeather != nil {
		if c.SpaceWeather.IPG != nil {
			kp = float64(c.SpaceWeather.IPG.Magnetic.Kp)
		}
		if c.SpaceWeather.KpLatest != nil && c.SpaceWeather.KpLatest.Kp > kp {
			kp = c.SpaceWeather.KpLatest.Kp
		}
	}
	change, rain, gust, trend := exposureFeatures(exposure)
	return scaleFeatures(idx, tempMean, pressure, precip, wind, uv, daylightH, eaqi, pm25, pollen, kp, change, rain, gust, trend)
}

// FeaturesFromForecast — вектор признаков на завтра (точка предсказания).
// Порядок признаков совпадает с FeaturesFromConditions.
func FeaturesFromForecast(f *model.ForecastDay) []float64 {
	if f == nil {
		return scaleFeatures(50, 15, 1013, 0, 10, 3, 12, 20, 10, 0, neutralKp, 0, 0, 0, 0)
	}
	var idx float64 = 50
	if f.DayIndex != nil {
		idx = f.DayIndex.Score
	}
	var exposure *model.Exposure
	tempMean, pressure, precip, wind, uv, daylightH := 15., 1013., 0., 0., 0., 12.
	if f.ForecastWeather != nil {
		w := f.ForecastWeather
		tempMean = (w.TempMax + w.TempMin) / 2
		if w.PressureMinMSL > 0 && w.PressureMaxMSL >= w.PressureMinMSL {
			pressure = (w.PressureMaxMSL + w.PressureMinMSL) / 2
		}
		precip = w.PrecipSum
		wind = w.WindMax
		uv = w.UVMax
		exposure = w.Exposure
		if w.DaylightKnown || w.DaylightSeconds > 0 {
			daylightH = w.DaylightSeconds / 3600
		}
	}
	var eaqi, pm25, pollen float64
	if f.AQForecast != nil {
		eaqi = f.AQForecast.EAQI
		pm25 = f.AQForecast.PM25
		pollen = f.AQForecast.PollenSum
	}
	change, rain, gust, trend := exposureFeatures(exposure)
	kp, known := f.ForecastKp()
	if !known {
		kp = neutralKp
	}
	return scaleFeatures(idx, tempMean, pressure, precip, wind, uv, daylightH, eaqi, pm25, pollen, kp, change, rain, gust, trend)
}

// TrainSample — обучающая пара: вектор признаков дня → оценка пользователя.
type TrainSample struct {
	Day, Submitted string
	X              []float64
	Y              float64
}

// SamplesBefore selects ratings already submitted before a local forecast date.
func SamplesBefore(samples []TrainSample, date string) []TrainSample {
	available := make([]TrainSample, 0, len(samples))
	for _, sample := range samples {
		if sample.Day != "" && sample.Day < date && sample.Submitted != "" && sample.Submitted < date {
			available = append(available, sample)
		}
	}
	return available
}

// Prediction — предсказанное самочувствие на завтра.
type Prediction struct {
	Value             float64  `json:"value"` // 0-100
	Confidence        string   `json:"confidence"`
	ConfidenceReasons []string `json:"confidence_reasons,omitempty"`
	Method            string   `json:"method"`
	RangeLow          float64  `json:"range_low"`
	RangeHigh         float64  `json:"range_high"`
}

// ModelInfo — как получено предсказание (для прозрачности ответа).
type ModelInfo struct {
	Replay     *ReplayMetrics     `json:"historical_replay,omitempty"`
	Samples    int                `json:"samples"`
	R2         float64            `json:"r2,omitempty"`      // hold-out R², только для регрессии с валидацией
	MAE        float64            `json:"mae,omitempty"`     // средняя ошибка на отложенных оценках
	Holdout    int                `json:"holdout,omitempty"` // сколько оценок отложено на проверку
	MeanRating float64            `json:"mean_rating,omitempty"`
	Weights    map[string]float64 `json:"weights,omitempty"` // веса регрессии по признакам
}

func clampScore(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// Predict — предсказание самочувствия на завтра.
// Цепочка деградации при малом числе оценок:
//
//	n == 0     → method=index_only: считаем, что пользователь ≈ «средний человек»,
//	             предсказание = завтрашний индекс качества дня;
//	0 < n < 12 → method=index_shift: средняя оценка пользователя,
//	             сдвинутая на разницу индексов завтра/в оценённые дни;
//	             ridge на меньшей выборке без hold-out валидации выучивает шум
//	             и расходится с индексом (антикорреляция весов);
//	n >= 12    → method=ridge_regression, и только если hold-out R² > 0 —
//	             иначе снова index_shift с честным confidence=low.
func Predict(samples []TrainSample, xTomorrow []float64, tomorrowIndex float64) (Prediction, ModelInfo) {
	n := len(samples)

	if n == 0 {
		v := clampScore(tomorrowIndex)
		return Prediction{
			Value: v, Confidence: "very_low", Method: "index_only",
			RangeLow: clampScore(v - 15), RangeHigh: clampScore(v + 15),
		}, ModelInfo{Samples: 0}
	}

	var sumY float64
	for _, s := range samples {
		sumY += s.Y
	}
	meanY := sumY / float64(n)

	// indexShift — сдвиг среднего по разнице индексов (деградация регрессии).
	indexShift := func() (Prediction, ModelInfo) {
		// X[1] = day_index/20 → восстанавливаем сырой индекс
		var sumIdx float64
		for _, s := range samples {
			if len(s.X) > 1 {
				sumIdx += s.X[1] * 20
			}
		}
		meanIdx := sumIdx / float64(n)
		v := clampScore(meanY + (tomorrowIndex - meanIdx))
		return Prediction{
			Value: v, Confidence: "low", Method: "index_shift",
			RangeLow: clampScore(v - 15), RangeHigh: clampScore(v + 15),
		}, ModelInfo{Samples: n, MeanRating: math.Round(meanY*10) / 10}
	}

	if n < minValidatedSamples {
		return indexShift()
	}

	holdout := min(5, n/4)
	train, test := samples[:n-holdout], samples[n-holdout:]
	if test[0].Day != "" {
		train = SamplesBefore(train, test[0].Day)
	}
	if len(train) < minRegressionSamples {
		return indexShift()
	}
	validationWeights := fitRidge(train, ridgeLambda)

	var testMean float64
	for _, s := range test {
		testMean += s.Y
	}
	testMean /= float64(holdout)
	var sumAbs, ssRes, ssTot float64
	for _, s := range test {
		residual := s.Y - dot(validationWeights, s.X)
		sumAbs += math.Abs(residual)
		ssRes += residual * residual
		centered := s.Y - testMean
		ssTot += centered * centered
	}
	mae := sumAbs / float64(holdout)
	var r2 float64
	if ssTot > 0 {
		r2 = max(0, 1-ssRes/ssTot)
	}
	if r2 <= 0 {
		p, info := indexShift()
		info.Holdout = holdout
		return p, info
	}

	w := fitRidge(samples, ridgeLambda)
	pred := clampScore(dot(w, xTomorrow))
	conf, spread := "medium", 11.0
	if n >= 14 && r2 >= 0.2 && mae <= 12 {
		conf, spread = "high", 7.0
	}

	weights := make(map[string]float64, len(FeatureNames))
	for i, name := range FeatureNames {
		if i < len(w) {
			weights[name] = math.Round(w[i]*100) / 100
		}
	}

	info := ModelInfo{
		Samples:    n,
		R2:         math.Round(r2*100) / 100,
		MAE:        math.Round(mae*10) / 10,
		Holdout:    holdout,
		MeanRating: math.Round(meanY*10) / 10,
		Weights:    weights,
	}

	return Prediction{
		Value: pred, Confidence: conf, Method: "ridge_regression",
		RangeLow: clampScore(pred - spread), RangeHigh: clampScore(pred + spread),
	}, info
}

// ProfileFactor — один личный триггер из обученной модели.
type ProfileFactor struct {
	Feature string  `json:"feature"` // идентификатор признака, подпись в i18n.Features
	Weight  float64 `json:"weight"`  // вес регрессии: + улучшает самочувствие, − ухудшает
	Impact  float64 `json:"impact"`  // размах вклада в пунктах оценки (|weight| × разброс признака)
}

// Profile — личные триггеры пользователя: признаки его ridge-модели,
// отсортированные по вкладу в оценку. Пусто при < 5 обучающих пар.
func Profile(samples []TrainSample) []ProfileFactor {
	n := len(samples)
	if n < minRegressionSamples {
		return nil
	}
	w := fitRidge(samples, ridgeLambda)

	// разброс каждого признака по истории пользователя
	d := len(samples[0].X)
	mean := make([]float64, d)
	std := make([]float64, d)
	for _, s := range samples {
		for i := 0; i < d; i++ {
			mean[i] += s.X[i]
		}
	}
	for i := range mean {
		mean[i] /= float64(n)
	}
	for _, s := range samples {
		for i := 0; i < d; i++ {
			std[i] += (s.X[i] - mean[i]) * (s.X[i] - mean[i])
		}
	}
	for i := range std {
		std[i] = math.Sqrt(std[i] / float64(n))
	}

	out := make([]ProfileFactor, 0, d-1)
	for i, name := range FeatureNames {
		if i == 0 || i >= len(w) || std[i] <= 1e-9 {
			continue // bias и неизменчивые признаки не интересны
		}
		out = append(out, ProfileFactor{
			Feature: name,
			Weight:  math.Round(w[i]*100) / 100,
			Impact:  math.Round(math.Abs(w[i])*std[i]*100) / 100,
		})
	}
	// по убыванию вклада
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Impact > out[j-1].Impact; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// ---- ridge-регрессия (аналитическое решение) ----

// fitRidge решает (XᵀX + λI) w = Xᵀy, не шринкуя bias.
func fitRidge(samples []TrainSample, lambda float64) []float64 {
	d := len(samples[0].X)
	A := make([][]float64, d)
	for i := range A {
		A[i] = make([]float64, d)
	}
	b := make([]float64, d)
	for _, s := range samples {
		for i := 0; i < d; i++ {
			b[i] += s.X[i] * s.Y
			for j := 0; j < d; j++ {
				A[i][j] += s.X[i] * s.X[j]
			}
		}
	}
	for i := 1; i < d; i++ { // bias (i=0) не регуляризуем
		A[i][i] += lambda
	}
	return solveLinear(A, b)
}

// solveLinear — метод Гаусса с частичным выбором ведущего элемента.
func solveLinear(A [][]float64, b []float64) []float64 {
	n := len(b)
	M := make([][]float64, n)
	for i := range M {
		M[i] = append(append([]float64{}, A[i]...), b[i])
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(M[r][col]) > math.Abs(M[piv][col]) {
				piv = r
			}
		}
		M[col], M[piv] = M[piv], M[col]
		if math.Abs(M[col][col]) < 1e-12 {
			continue
		}
		inv := 1 / M[col][col]
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := M[r][col] * inv
			if f == 0 {
				continue
			}
			for c := col; c <= n; c++ {
				M[r][c] -= f * M[col][c]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		if math.Abs(M[i][i]) > 1e-12 {
			x[i] = M[i][n] / M[i][i]
		}
	}
	return x
}

func dot(w, x []float64) float64 {
	var s float64
	for i := range w {
		if i < len(x) {
			s += w[i] * x[i]
		}
	}
	return s
}
