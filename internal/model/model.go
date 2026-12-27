package model

import "time"

// User — пользователь PSP. Локация опциональна (LocationSet=false →
// Latitude/Longitude = 0); email/пароль/OAuth-привязки — способы входа.
type User struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Email     string  `json:"email,omitempty"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone"` // IANA, напр. Europe/Moscow; резолвится по координатам
	Locale    string  `json:"locale"`   // BCP-47 первичный подтег (en/ru…) — язык ответов API
	// LocationSet — задана ли локация (latitude/longitude в БД не NULL).
	// Клиент обязан смотреть на это поле, а не на нулевые координаты.
	LocationSet bool `json:"location_set"`
	// HasPassword — задан ли пароль (password_hash).
	HasPassword bool `json:"has_password"`
	// OAuthProviders — отсортированный список привязанных провайдеров
	// (yandex/vk/google); опускается, если пуст.
	OAuthProviders []string `json:"oauth_providers,omitempty"`
	// PasswordHash — bcrypt-хеш; никогда не отдаётся в JSON.
	PasswordHash string `json:"-"`
	// ApiToken — персональный токен доступа (Bearer / X-API-Key).
	// Отдаётся в JSON только при создании и сбросе, в остальных ответах скрыт.
	ApiToken   string    `json:"api_token,omitempty"`
	NotifyHour *int      `json:"notify_hour,omitempty"` // час местного времени утреннего дайджеста
	WebhookURL *string   `json:"webhook_url,omitempty"` // куда отправлять дайджест
	BirthDate  *string   `json:"birth_date,omitempty"`  // YYYY-MM-DD — для солнечного знака и гороскопов
	SunSign    string    `json:"sun_sign,omitempty"`    // вычисляется из BirthDate, только для чтения
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Weather — текущая погода (Open-Meteo).
type Weather struct {
	DayEndsAt       time.Time `json:"-"`
	WeatherModel    string    `json:"weather_model,omitempty"`
	Exposure        *Exposure `json:"exposure,omitempty"`
	Timezone        string    `json:"timezone"`
	Time            string    `json:"time"`
	Temperature     float64   `json:"temperature_c"`
	ApparentTemp    float64   `json:"apparent_temperature_c"`
	Humidity        float64   `json:"humidity_pct"`
	SurfacePressure float64   `json:"surface_pressure_hpa"`
	PressureMSL     float64   `json:"pressure_msl_hpa"`
	PressureTrend3h float64   `json:"pressure_trend_3h_hpa"` // + рост, − падение (метеопатический триггер)
	WindSpeed       float64   `json:"wind_speed_kmh"`
	WindGusts       float64   `json:"wind_gusts_kmh"`
	WindDirection   float64   `json:"wind_direction_deg"`
	CloudCover      float64   `json:"cloud_cover_pct"`
	Precipitation   float64   `json:"precipitation_mm"`
	WeatherCode     int       `json:"weather_code"`
	UVIndex         float64   `json:"uv_index"`
	Sunrise         string    `json:"sunrise"`
	Sunset          string    `json:"sunset"`
	DaylightKnown   bool      `json:"daylight_known,omitempty"` // отличает полярную ночь от пропуска
	DaylightSeconds float64   `json:"daylight_seconds"`
	TempMin         float64   `json:"temp_min_c"`
	TempMax         float64   `json:"temp_max_c"`
	PressureMinMSL  float64   `json:"pressure_msl_min_hpa"`
	PressureMaxMSL  float64   `json:"pressure_msl_max_hpa"`
	// Дневные агрегаты за сегодня (Open-Meteo daily) — те же величины,
	// что несёт ForecastWeather: по ним считается индекс качества дня,
	// чтобы он не расходился с прогнозом «на завтра» и не прыгал в течение дня.
	WindMax      float64 `json:"wind_max_kmh"`
	UVMax        float64 `json:"uv_index_max"`
	PrecipSum    float64 `json:"precipitation_sum_mm"`
	HumidityMean float64 `json:"humidity_mean_pct"`
}

// AirQuality — качество воздуха и пыльца (Open-Meteo / CAMS).
type AirQuality struct {
	Timezone    string             `json:"-"`
	AirMeans    map[string]float64 `json:"air_means,omitempty"`
	PollenPeaks map[string]float64 `json:"pollen_peaks,omitempty"`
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
	// Дневные агрегаты за сегодня: средние EAQI/PM2.5 за сутки и максимум
	// пыльцы за час — зеркалят AQForecast и используются индексом качества дня
	// (текущий час оставлен в полях выше для отображения «сейчас»).
	DayEAQI      float64 `json:"day_eaqi,omitempty"`
	DayPM25      float64 `json:"day_pm25,omitempty"`
	DayPollenMax float64 `json:"day_pollen_max,omitempty"`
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
	Xray      IPGField `json:"xray"`
	Magnetic  IPGField `json:"magnetic"`
	Particles IPGField `json:"particles"`
}

// KpIndex — планетарный Kp (NOAA SWPC), минутная оценка.
type KpIndex struct {
	Time string  `json:"time"`
	Kp   float64 `json:"kp"`
}

// SpaceWeather — геомагнитная обстановка (ИПГ + SWPC).
type SpaceWeather struct {
	Xray     *SolarFlux   `json:"xray_01_08_nm_w_m2,omitempty"`
	Protons  *SolarFlux   `json:"protons_ge10_mev_pfu,omitempty"`
	Flares   *SolarFlares `json:"flares,omitempty"`
	Scales   *NOAAScales  `json:"noaa_scales,omitempty"`
	IPG      *IPGStatus   `json:"ipg,omitempty"`
	KpLatest *KpIndex     `json:"kp_latest,omitempty"`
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

// Fire — активный очаг пожара (NASA FIRMS, VIIRS).
type Fire struct {
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	BrightTi4  float64 `json:"bright_ti4"` // яркость очага, К (~329–367)
	FRP        float64 `json:"frp_mw"`     // радиационная мощность, МВт
	Confidence string  `json:"confidence,omitempty"`
	Satellite  string  `json:"satellite,omitempty"`
	AcquiredAt string  `json:"acquired_at,omitempty"` // UTC RFC3339
	DistanceKm float64 `json:"distance_km"`
}

// Fires — пожарная обстановка вокруг пользователя.
// Count — все очаги в радиусе, Fires — ближайшие limit для ответа.
type Fires struct {
	FetchedAt time.Time `json:"fetched_at"`
	RadiusKm  float64   `json:"radius_km"`
	Count     int       `json:"count"`
	NearestKm float64   `json:"nearest_km,omitempty"`
	MaxFRP    float64   `json:"max_frp_mw,omitempty"`
	Fires     []Fire    `json:"fires"`
}

// StationAQ — свежие инструментальные замеры с ближайшей станции
// мониторинга качества воздуха (OpenAQ). Только значения не старше 48 ч;
// ключ — имя параметра (pm25/pm10/o3/no2/so2/co), значения в мкг/м³.
type StationAQ struct {
	StationID  int64              `json:"station_id"`
	Name       string             `json:"name"`
	DistanceKm float64            `json:"distance_km"`
	UpdatedAt  time.Time          `json:"updated_at"` // самый свежий из замеров
	Values     map[string]float64 `json:"values"`
}

// Location — точка, для которой собраны условия.
type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone,omitempty"`
}

// ClimateNormals — сезонная норма для точки и месяца: многолетние средние
// температуры и давления (архив ERA5 через Open-Meteo). Индекс качества дня
// штрафует отклонения от этой нормы, а не от абсолютных констант, —
// «холодный день» в Сингапуре и Рейкьявике значит разное.
type ClimateNormals struct {
	Month          int     `json:"month"`
	Years          int     `json:"years"` // охват ретроспективы
	NormalTempC    float64 `json:"normal_temp_c"`
	NormalPressure float64 `json:"normal_pressure_hpa"`
}

// Conditions — агрегированный снапшот всех природных условий.
// Каждый блок независим: отказ источника не ломает ответ,
// ошибка попадает в Errors, остальное отдаётся.
type Conditions struct {
	WeatherKit     *WeatherKitConditions `json:"weatherkit,omitempty"`
	Location       *Location             `json:"location"`
	FetchedAt      time.Time             `json:"fetched_at"`
	Weather        *Weather              `json:"weather,omitempty"`
	AirQuality     *AirQuality           `json:"air_quality,omitempty"`
	StationAQ      *StationAQ            `json:"station_aq,omitempty"` // инструментальные замеры ближайшей станции
	SpaceWeather   *SpaceWeather         `json:"space_weather,omitempty"`
	Seismic        *Seismic              `json:"seismic,omitempty"`
	Fires          *Fires                `json:"fires,omitempty"`
	OfficialAlerts *OfficialAlerts       `json:"official_alerts,omitempty"` // официальные CAP-предупреждения рядом с точкой
	Climate        *ClimateNormals       `json:"climate,omitempty"`         // сезонная норма месяца для этой точки
	DayIndex       *DayIndex             `json:"day_index,omitempty"`       // индекс качества дня, считается из блоков выше
	Astro          *Astro                `json:"astro,omitempty"`           // детерминированная астрономия/астрология, локальный счёт
	Personal       *Personal             `json:"personal,omitempty"`        // персональная надстройка индекса дня (нужен birth_date)
	Errors         map[string]string     `json:"errors,omitempty"`
}

// AstroBody — одно тело: геоцентрическая тропическая долгота, знак, ретроградность.
type AstroBody struct {
	Name      string  `json:"name"`
	Longitude float64 `json:"longitude"` // 0..360
	Sign      string  `json:"sign"`
	Retro     bool    `json:"retro,omitempty"`
}

// AstroAspect — мажорный аспект между двумя телами (орбис ≤ 6°).
type AstroAspect struct {
	Type string  `json:"type"` // conjunction/sextile/square/trine/opposition
	A    string  `json:"a"`
	B    string  `json:"b"`
	Orb  float64 `json:"orb"`
}

// Astro — астро-снапшот момента: локальный детерминированный счёт,
// НЕ участвует в индексе качества дня; это данные для проверки гипотезы.
type Astro struct {
	Time             time.Time     `json:"time"`
	SunLongitude     float64       `json:"sun_longitude"`
	SunSign          string        `json:"sun_sign"`
	MoonLongitude    float64       `json:"moon_longitude"`
	MoonSign         string        `json:"moon_sign"`
	MoonIllumination float64       `json:"moon_illumination"` // 0..1
	MoonAgeDays      float64       `json:"moon_age_days"`     // 0..29.53
	MoonPhase        string        `json:"moon_phase"`        // new/waxing_crescent/…/waning_crescent
	Bodies           []AstroBody   `json:"bodies"`            // Mercury..Pluto
	RetroCount       int           `json:"retro_count"`
	Aspects          []AstroAspect `json:"aspects,omitempty"`
	AspectCount      int           `json:"aspect_count"`
	StressAspects    int           `json:"stress_aspects"` // square + opposition
}

// Personal содержит справочные сведения и независимую оценку физического состояния.
type Personal struct {
	MLFactors        []IndexFactor `json:"ml_factors,omitempty"`
	SunSign          string        `json:"sun_sign"`
	SunLongitude     float64       `json:"sun_longitude"`       // натальная долгота Солнца, 0..360
	Aspects          []AstroAspect `json:"aspects,omitempty"`   // транзиты к натальному Солнцу (B = "Sun")
	MoonHarmony      string        `json:"moon_harmony"`        // harmonious/tense — стихия Луны vs стихия натального Солнца
	Delta            float64       `json:"delta"`               // фактическая поправка в пределах шкалы
	PersonalDayIndex float64       `json:"personal_day_index"`  // clamp(dayIndex+delta), 0..100
	MlDelta          float64       `json:"ml_delta"`            // личная ML-поправка до ограничения шкалой
	MlSamples        int           `json:"ml_samples"`          // валидных пар «оценка ↔ её местный день»
	MlConfidence     string        `json:"ml_confidence"`       // none/low/medium/high — честность личной модели
	NormMode         string        `json:"norm_mode,omitempty"` // personal/blended/climate/default — источник нормы давления
}

// Horoscope — ежедневный текст гороскопа (freehoroscopeapi.com).
type Horoscope struct {
	Sign      string `json:"sign"`
	Date      string `json:"date"`
	Period    string `json:"period"` // daily/weekly/monthly
	Horoscope string `json:"horoscope"`
}

// IndexFactor — вклад фактора в индекс качества дня (отрицательный штраф в пунктах).
type IndexFactor struct {
	Name  string  `json:"name"`
	Delta float64 `json:"delta"`
}

type IndexDataQuality struct {
	Status  string   `json:"status"`
	Missing []string `json:"missing"`
}

// DayIndex — индекс качества дня: 100 = идеально, ниже — хуже.
// Score собирается из штрафов Factors, каждый штраф объясним.
type DayIndex struct {
	Components  map[string]float64 `json:"components"`
	Band        string             `json:"band"`
	Coverage    float64            `json:"coverage"`
	Score       float64            `json:"score"`
	Factors     []IndexFactor      `json:"factors"`
	DataQuality *IndexDataQuality  `json:"data_quality,omitempty"`
}

// Rating — самооценка самочувствия пользователем (0–100, 100 = отлично).
// Одна редактируемая запись хранится на целевой местный день rated_for;
// rated_on — местный день момента ввода, received_at — серверное время
// последнего получения, first_received_at — первого получения записи.
type Rating struct {
	ID              int64     `json:"id"`
	UserID          int64     `json:"user_id"`
	Value           int       `json:"value"`
	Note            string    `json:"note,omitempty"`
	RatedAt         time.Time `json:"rated_at"`
	RatedOn         string    `json:"rated_on"`
	RatedFor        string    `json:"rated_for"`
	ReceivedAt      time.Time `json:"received_at,omitzero"`
	FirstReceivedAt time.Time `json:"first_received_at,omitzero"`
}

// RatingRevision — сохранённая предыдущая версия оценки.
type RatingRevision struct {
	ID         int64     `json:"id"`
	RatingID   int64     `json:"rating_id"`
	Value      int       `json:"value"`
	Note       string    `json:"note,omitempty"`
	RatedOn    string    `json:"rated_on"`
	RatedFor   string    `json:"rated_for"`
	RatedAt    time.Time `json:"rated_at"`
	ReceivedAt time.Time `json:"received_at"`
	ArchivedAt time.Time `json:"archived_at"`
}

// IssuedReplayMetrics compares forecasts actually issued on an earlier day with
// the ratings users later submitted for those target dates.
type IssuedReplayMetrics struct {
	Count             int      `json:"count"`
	HorizonDays       int      `json:"horizon_days"`
	MAE               float64  `json:"mae"`
	Bias              float64  `json:"bias"`
	IntervalHitRate   *float64 `json:"interval_hit_rate,omitempty"`
	MeanBaselineMAE   *float64 `json:"mean_baseline_mae,omitempty"`
	LastBaselineMAE   *float64 `json:"last_baseline_mae,omitempty"`
	DirectionAccuracy *float64 `json:"direction_accuracy,omitempty"`
	LowDayRecall      *float64 `json:"low_day_recall,omitempty"`
	AvgIntervalWidth  float64  `json:"avg_interval_width"`
	RelativeGainMean  *float64 `json:"relative_gain_vs_mean,omitempty"`
	RelativeGainLast  *float64 `json:"relative_gain_vs_last,omitempty"`
}

// ForecastWeather — прогноз погоды на завтра (daily-строка Open-Meteo).
type ForecastWeather struct {
	Timezone        string    `json:"-"`
	WeatherModel    string    `json:"weather_model,omitempty"`
	Exposure        *Exposure `json:"exposure,omitempty"`
	Date            string    `json:"date"`
	TempMax         float64   `json:"temp_max_c"`
	TempMin         float64   `json:"temp_min_c"`
	PressureMaxMSL  float64   `json:"pressure_msl_max_hpa"`
	PressureMinMSL  float64   `json:"pressure_msl_min_hpa"`
	PrecipSum       float64   `json:"precipitation_sum_mm"`
	WindMax         float64   `json:"wind_max_kmh"`
	UVMax           float64   `json:"uv_index_max"`
	HumidityMean    float64   `json:"humidity_mean_pct"`
	Sunrise         string    `json:"sunrise"`
	Sunset          string    `json:"sunset"`
	DaylightKnown   bool      `json:"daylight_known,omitempty"` // отличает полярную ночь от пропуска
	DaylightSeconds float64   `json:"daylight_seconds"`
}

// AQForecast — прогноз качества воздуха на завтра (среднее за день).
type AQForecast struct {
	AirMeans    map[string]float64 `json:"air_means,omitempty"`
	PollenPeaks map[string]float64 `json:"pollen_peaks,omitempty"`
	Date        string             `json:"-"`
	EAQI        float64            `json:"european_aqi"`
	PM25        float64            `json:"pm2_5"`
	PollenSum   float64            `json:"pollen_sum"` // максимум суммы зёрен/м³ за час дня
}

// ForecastDay — сводка «завтра»: погода + воздух + предполагаемый Kp + индекс дня.
type ForecastDay struct {
	WeatherKitAttribution *WeatherKitAttribution `json:"weatherkit_attribution,omitempty"`
	SpaceForecast         []SpaceOutlook         `json:"space_forecast_utc,omitempty"`
	ModelScores           map[string]float64     `json:"model_scores,omitempty"`
	ModelSpread           *float64               `json:"model_spread,omitempty"`
	*ForecastWeather
	*AQForecast
	StormLevel *int      `json:"geomagnetic_storm_g,omitempty"`
	KpAssumed  float64   `json:"kp_assumed"`
	KpSource   string    `json:"kp_source,omitempty"` // "persisted" | "forecast" — откуда оценка Kp
	DayIndex   *DayIndex `json:"day_index"`
	Astro      *Astro    `json:"astro,omitempty"` // астро-снапшот полудня завтрашнего дня
}

// ForecastKp reports Kp predicted for the target day.
func (f ForecastDay) ForecastKp() (float64, bool) {
	return f.KpAssumed, f.KpSource == "forecast" && f.KpAssumed >= 0 && f.KpAssumed <= 9
}

// ForecastRange is the min and max score across comparable weather models.
type ForecastRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// PlanningIndex holds the first usable index and model range published for a
// target date during the current local day.
type PlanningIndex struct {
	WeatherKitAttribution *WeatherKitAttribution `json:"weatherkit_attribution,omitempty"`
	DayIndex              *DayIndex              `json:"day_index"`
	ModelRange            *ForecastRange         `json:"model_range,omitempty"`
	UpdatedAt             time.Time              `json:"updated_at"`
}

// WeeklyForecastDay pairs the stable planning index with the latest forecast.
// A date without a usable forecast still has a row.
type WeeklyForecastDay struct {
	WeatherKitAttribution *WeatherKitAttribution `json:"weatherkit_attribution,omitempty"`
	Date                  string                 `json:"date"`
	DayIndex              *DayIndex              `json:"day_index,omitempty"`
	ModelRange            *ForecastRange         `json:"model_range,omitempty"`
	UpdatedAt             *time.Time             `json:"updated_at,omitempty"`
	Stale                 bool                   `json:"stale"`
	Plan                  *PlanningIndex         `json:"plan,omitempty"`
	PersonalDayIndex      *float64               `json:"personal_day_index,omitempty"`
}

// PreviousDay describes one completed local day before today in the forecast
// payload: its last usable day index and the personal index for that day.
type PreviousDay struct {
	Date             string    `json:"date"`
	DayIndex         *DayIndex `json:"day_index,omitempty"`
	PersonalDayIndex *float64  `json:"personal_day_index,omitempty"`
}

// Exposure — сводка почасовых данных местного дня. nil означает пропуск.
type Exposure struct {
	PressureKnown bool       `json:"pressure_known,omitempty"`
	ChangeKnown   bool       `json:"change_known,omitempty"`
	ApparentPeak  *float64   `json:"apparent_peak_c,omitempty"`
	Apparent      *float64   `json:"apparent_mean_c,omitempty"`
	Night         *float64   `json:"night_mean_c,omitempty"`
	Sunshine      *float64   `json:"sunshine_hours,omitempty"`
	Cloud         *float64   `json:"cloud_pct,omitempty"`
	RainHours     float64    `json:"rain_hours"`
	Gust          float64    `json:"gust_kmh"`
	FogHours      float64    `json:"fog_hours"`
	Pressure      [4]float64 `json:"pressure_changes_hpa"`
	TempChange    float64    `json:"temp_change_c"`
	PriorStress   int        `json:"prior_stress_days"`
}
