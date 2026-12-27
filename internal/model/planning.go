package model

import "time"

// PlanningWindows — ближайшие окна для прогулки/проветривания по почасовому
// прогнозу выбранной погодной модели (только дневные часы 07:00–22:00,
// горизонт до 48 ч). Блок независим от индекса дня.
type PlanningWindows struct {
	WeatherKitAttribution   *WeatherKitAttribution `json:"weatherkit_attribution,omitempty"`
	GeneratedAt             time.Time              `json:"generated_at"`
	Timezone                string                 `json:"timezone"`
	Source                  string                 `json:"source"`
	HourlyForecastUpdatedAt *time.Time             `json:"hourly_forecast_updated_at,omitempty"`
	DataQuality             PlanningDataQuality    `json:"data_quality"`
	Windows                 []PlanningWindow       `json:"windows"`
}

// PlanningDataQuality — полнота почасовых полей прогноза.
type PlanningDataQuality struct {
	Status  string   `json:"status"` // complete | partial | limited
	Missing []string `json:"missing"`
}

// PlanningWindow — непрерывное окно подходящих часов (2–4 ч).
type PlanningWindow struct {
	Start    time.Time       `json:"start"`
	End      time.Time       `json:"end"`
	Hours    int             `json:"hours"`
	Score    float64         `json:"score"`
	Reasons  []string        `json:"reasons"`
	Cautions []string        `json:"cautions"`
	Missing  []string        `json:"missing"`
	Metrics  PlanningMetrics `json:"metrics"`
}

// PlanningMetrics — осреднённые/экстремальные метрики окна. Известные поля
// заполняются, отсутные опускаются (не подменяются нулём).
type PlanningMetrics struct {
	ApparentTempC        *float64 `json:"apparent_temp_c,omitempty"`
	WindKmh              *float64 `json:"wind_kmh,omitempty"`
	GustKmh              *float64 `json:"gust_kmh,omitempty"`
	PrecipProbabilityPct *float64 `json:"precip_probability_pct,omitempty"`
	PrecipitationMm      *float64 `json:"precipitation_mm,omitempty"`
	UVIndex              *float64 `json:"uv_index,omitempty"`
}
