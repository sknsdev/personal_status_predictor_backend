package model

import "encoding/json"

const WeatherKitModel = "apple_weatherkit"

// WeatherKitAttribution accompanies direct and derived Apple Weather data.
type WeatherKitAttribution struct {
	Name         string `json:"name"`
	LegalURL     string `json:"legal_url"`
	MarkLightURL string `json:"mark_light_url"`
	MarkDarkURL  string `json:"mark_dark_url"`
	Modified     bool   `json:"modified"`
}

// WeatherKitConditions contains the weather-dependent index calculated using
// Apple data and the optional, region-dependent short-term datasets.
type WeatherKitConditions struct {
	Attribution     *WeatherKitAttribution `json:"attribution"`
	ConditionCode   string                 `json:"condition_code,omitempty"`
	Daylight        *bool                  `json:"is_daylight,omitempty"`
	DewPointC       *float64               `json:"dew_point_c,omitempty"`
	VisibilityM     *float64               `json:"visibility_m,omitempty"`
	PrecipIntensity *float64               `json:"precipitation_intensity_mm_h,omitempty"`
	PressureTrend   *string                `json:"pressure_trend,omitempty"`
	DayIndex        *DayIndex              `json:"day_index,omitempty"`
	Weather         *Weather               `json:"weather,omitempty"`
	NextHour        json.RawMessage        `json:"forecast_next_hour,omitempty"`
	WeatherAlerts   json.RawMessage        `json:"weather_alerts,omitempty"`
}
