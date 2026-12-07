package model

import "time"

// User — пользователь с геолокацией.
type User struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Latitude  float64   `json:"latitude"`
	Longitude float64   `json:"longitude"`
	Timezone  string    `json:"timezone"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Weather — текущая погода (Open-Meteo).
type Weather struct {
	Timezone         string  `json:"timezone"`
	Time             string  `json:"time"`
	Temperature      float64 `json:"temperature_c"`
	ApparentTemp     float64 `json:"apparent_temperature_c"`
	Humidity         float64 `json:"humidity_pct"`
	SurfacePressure  float64 `json:"surface_pressure_hpa"`
	PressureMSL      float64 `json:"pressure_msl_hpa"`
	PressureTrend3h  float64 `json:"pressure_trend_3h_hpa"` // + рост, − падение (метеопатический триггер)
	WindSpeed        float64 `json:"wind_speed_kmh"`
	WindGusts        float64 `json:"wind_gusts_kmh"`
	WindDirection    float64 `json:"wind_direction_deg"`
	CloudCover       float64 `json:"cloud_cover_pct"`
	Precipitation    float64 `json:"precipitation_mm"`
	WeatherCode      int     `json:"weather_code"`
	UVIndex          float64 `json:"uv_index"`
	Sunrise          string  `json:"sunrise"`
	Sunset           string  `json:"sunset"`
	DaylightSeconds  float64 `json:"daylight_seconds"`
	TempMin          float64 `json:"temp_min_c"`
	TempMax          float64 `json:"temp_max_c"`
	PressureMinMSL   float64 `json:"pressure_msl_min_hpa"`
	PressureMaxMSL   float64 `json:"pressure_msl_max_hpa"`
}

// AirQuality — качество воздуха и пыльца (Open-Meteo / CAMS).
type AirQuality struct {
	Time        string             `json:"time"`
	PM25        float64            `json:"pm2_5"`
	PM10        float64            `json:"pm10"`
	EuropeanAQI float64            `json:"european_aqi"`
	Ozone       float64            `json:"ozone"`
	NO2         float64            `json:"nitrogen_dioxide"`
	SO2         float64            `json:"sulphur_dioxide"`
	CO          float64            `json:"carbon_monoxide"`
	Dust        float64            `json:"dust"`
	Pollen      map[string]float64 `json:"pollen,omitempty"` // только ненулевые: alder/birch/grass/ragweed
}

// IPGField — одна метрика ФГБУ «ИПГ» (Росгидромет).
type IPGField struct {
	Time        string `json:"time"`
	Ball        int    `json:"ball,omitempty"`
	Kp          int    `json:"kp,omitempty"`
	Description string `json:"description"`
}

// IPGStatus — оперативная сводка ИПГ: рентген Солнца, магнитное поле, протоны.
type IPGStatus struct {
	Xray     IPGField `json:"xray"`
	Magnetic IPGField `json:"magnetic"`
	Particles IPGField `json:"particles"`
}

// KpIndex — планетарный Kp (NOAA SWPC), минутная оценка.
type KpIndex struct {
	Time string  `json:"time"`
	Kp   float64 `json:"kp"`
}

// SpaceWeather — геомагнитная обстановка (ИПГ + SWPC).
type SpaceWeather struct {
	IPG      *IPGStatus `json:"ipg,omitempty"`
	KpLatest *KpIndex   `json:"kp_latest,omitempty"`
}

// QuakeEvent — землетрясение около пользователя.
type QuakeEvent struct {
	Magnitude  float64 `json:"magnitude"`
	Place      string  `json:"place"`
	Time       string  `json:"time"`
	DistanceKm float64 `json:"distance_km"`
	DepthKm    float64 `json:"depth_km"`
}

// Seismic — сейсмическая обстановка рядом с пользователем.
type Seismic struct {
	FetchedAt time.Time    `json:"fetched_at"`
	Events    []QuakeEvent `json:"events"`
}

// Location — точка, для которой собраны условия.
type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone,omitempty"`
}

// Conditions — агрегированный снапшот всех природных условий.
// Каждый блок независим: отказ источника не ломает ответ,
// ошибка попадает в Errors, остальное отдаётся.
type Conditions struct {
	Location     *Location       `json:"location"`
	FetchedAt    time.Time       `json:"fetched_at"`
	Weather      *Weather       `json:"weather,omitempty"`
	AirQuality   *AirQuality     `json:"air_quality,omitempty"`
	SpaceWeather *SpaceWeather   `json:"space_weather,omitempty"`
	Seismic      *Seismic       `json:"seismic,omitempty"`
	Errors       map[string]string `json:"errors,omitempty"`
}
