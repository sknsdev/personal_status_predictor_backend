package wellbeing

import (
	"math"

	"psp/internal/model"
)

// minRegressionSamples — минимум пар «условия → оценка» для личной регрессии;
// пока их меньше, предсказание деградирует к среднему со сдвигом по индексу.
const minRegressionSamples = 5

// ridgeLambda — сила гребневой регуляризации (в масштабированных признаках).
const ridgeLambda = 2.0

// FeatureNames — порядок признаков в векторе модели (bias первый).
var FeatureNames = []string{
	"bias", "day_index", "temp_mean", "pressure_dev", "precip",
	"wind", "uv", "daylight", "eaqi", "pm2_5", "pollen", "kp",
}

// scaleFeatures — общий вектор признаков (порядок = FeatureNames).
// Масштабы подобраны так, чтобы типичные значения были порядка единицы.
func scaleFeatures(idx, tempMean, pressureMSL, precip, wind, uv, daylightH, eaqi, pm25, pollen, kp float64) []float64 {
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
	}
}

// FeaturesFromConditions — вектор признаков из снапшота условий (обучающая пара).
func FeaturesFromConditions(c *model.Conditions) []float64 {
	if c == nil {
		return scaleFeatures(50, 15, 1013, 0, 10, 3, 12, 20, 10, 0, 2)
	}
	idx := DayQualityIndex(c).Score
	var tempMean, pressure, precip, wind, uv, daylightH float64
	if c.Weather != nil {
		w := c.Weather
		tempMean = w.Temperature
		if w.TempMax != 0 || w.TempMin != 0 {
			tempMean = (w.TempMax + w.TempMin) / 2
		}
		pressure = w.PressureMSL
		precip = w.Precipitation
		wind = w.WindSpeed
		uv = w.UVIndex
		daylightH = w.DaylightSeconds / 3600
	}
	var eaqi, pm25, pollen float64
	if c.AirQuality != nil {
		eaqi = c.AirQuality.EuropeanAQI
		pm25 = c.AirQuality.PM25
		for _, p := range c.AirQuality.Pollen {
			pollen += p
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
	return scaleFeatures(idx, tempMean, pressure, precip, wind, uv, daylightH, eaqi, pm25, pollen, kp)
}

// FeaturesFromForecast — вектор признаков на завтра (точка предсказания).
// Порядок признаков совпадает с FeaturesFromConditions.
func FeaturesFromForecast(f *model.ForecastDay) []float64 {
	if f == nil {
		return scaleFeatures(50, 15, 1013, 0, 10, 3, 12, 20, 10, 0, 2)
	}
	var idx float64 = 50
	if f.DayIndex != nil {
		idx = f.DayIndex.Score
	}
	var tempMean, pressure, precip, wind, uv, daylightH float64
	if f.ForecastWeather != nil {
		w := f.ForecastWeather
		tempMean = (w.TempMax + w.TempMin) / 2
		pressure = (w.PressureMaxMSL + w.PressureMinMSL) / 2
		precip = w.PrecipSum
		wind = w.WindMax
		uv = w.UVMax
		daylightH = w.DaylightSeconds / 3600
	}
	var eaqi, pm25, pollen float64
	if f.AQForecast != nil {
		eaqi = f.AQForecast.EAQI
		pm25 = f.AQForecast.PM25
		pollen = f.AQForecast.PollenSum
	}
	return scaleFeatures(idx, tempMean, pressure, precip, wind, uv, daylightH, eaqi, pm25, pollen, f.KpAssumed)
}

// TrainSample — обучающая пара: вектор признаков дня → оценка пользователя.
type TrainSample struct {
	X []float64
	Y float64
}

// Prediction — предсказанное самочувствие на завтра.
type Prediction struct {
	Value      float64 `json:"value"` // 0-100
	Confidence string  `json:"confidence"`
	Method     string  `json:"method"`
	RangeLow   float64 `json:"range_low"`
	RangeHigh  float64 `json:"range_high"`
}

// ModelInfo — как получено предсказание (для прозрачности ответа).
type ModelInfo struct {
	Samples    int                `json:"samples"`
	R2         float64            `json:"r2,omitempty"`         // in-sample, только для регрессии
	MeanRating float64            `json:"mean_rating,omitempty"`
	Weights    map[string]float64 `json:"weights,omitempty"`    // веса регрессии по признакам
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
//   n == 0            → method=index_only: считаем, что пользователь ≈ «средний человек»,
//                       предсказание = завтрашний индекс качества дня;
//   0 < n < 5         → method=index_shift: средняя оценка пользователя,
//                       сдвинутая на разницу индексов завтра/в оценённые дни;
//   n >= 5            → method=ridge_regression: личная модель на признаках условий.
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

	if n < minRegressionSamples {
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

	w := fitRidge(samples, ridgeLambda)
	pred := clampScore(dot(w, xTomorrow))

	// in-sample R² — мера того, насколько модель вообще объясняет оценки
	var ssRes, ssTot float64
	for _, s := range samples {
		e := s.Y - dot(w, s.X)
		ssRes += e * e
		d := s.Y - meanY
		ssTot += d * d
	}
	r2 := 0.0
	if ssTot > 0 {
		r2 = 1 - ssRes/ssTot
		if r2 < 0 {
			r2 = 0
		}
	}

	conf, spread := "medium", 11.0
	if n >= 14 && r2 >= 0.25 {
		conf, spread = "high", 7.0
	}

	weights := make(map[string]float64, len(FeatureNames))
	for i, name := range FeatureNames {
		if i < len(w) {
			weights[name] = math.Round(w[i]*100) / 100
		}
	}

	return Prediction{
		Value: pred, Confidence: conf, Method: "ridge_regression",
		RangeLow: clampScore(pred - spread), RangeHigh: clampScore(pred + spread),
	}, ModelInfo{
		Samples:    n,
		R2:         math.Round(r2*100) / 100,
		MeanRating: math.Round(meanY*10) / 10,
		Weights:    weights,
	}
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
