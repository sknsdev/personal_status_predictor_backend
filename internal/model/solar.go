package model

import "time"

// SolarFlux uses the units specified by the enclosing SpaceWeather field.
type SolarFlux struct {
	Time     time.Time `json:"time"`
	Flux     float64   `json:"flux"`
	PeakTime time.Time `json:"peak_time_24h"`
	Peak     float64   `json:"peak_24h"`
	Samples  int       `json:"samples_24h"`
}

type SolarFlare struct {
	Begin time.Time `json:"begin_time"`
	Peak  time.Time `json:"max_time"`
	Class string    `json:"max_class"`
	Flux  float64   `json:"max_xrlong"`
}

type SolarFlares struct {
	AsOf      time.Time   `json:"as_of"`
	Count     int         `json:"count_24h"`
	Strongest *SolarFlare `json:"strongest_24h,omitempty"`
	Latest    *SolarFlare `json:"latest_7d,omitempty"`
}

type NOAAScales struct {
	Time      time.Time      `json:"time"`
	Radio     int            `json:"radio_blackout_r"`
	Radiation int            `json:"radiation_storm_s"`
	Magnetic  int            `json:"geomagnetic_storm_g"`
	Outlook   []SpaceOutlook `json:"forecast_utc,omitempty"`
}

type SpaceOutlook struct {
	Date       string `json:"date_utc"`
	RadioMinor int    `json:"r1_r2_pct"`
	RadioMajor int    `json:"r3_r5_pct"`
	Radiation  int    `json:"s1_plus_pct"`
	Magnetic   int    `json:"geomagnetic_storm_g"`
}
