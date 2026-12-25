// Package features projects observations and forecasts onto the same set of
// environmental predictors. Missing keys mean unavailable, not zero.
package features

import (
	"math"

	"psp/internal/model"
)

type Day struct {
	Date      string             `json:"date"`
	Values    map[string]float64 `json:"values"`
	Rating    *float64           `json:"rating,omitempty"`
	Submitted string             `json:"submitted,omitempty"`
}

// Forecast only includes variables available at forecast time.
func Forecast(f *model.ForecastDay) map[string]float64 {
	v := map[string]float64{}
	if f == nil {
		return v
	}
	if f.DayIndex != nil {
		v["day_index"] = f.DayIndex.Score
	}
	if w := f.ForecastWeather; w != nil {
		weather(v, w)
	}
	if a := f.AQForecast; a != nil {
		if a.AirMeans != nil {
			airMeans(v, a.AirMeans)
		} else {
			v["eaqi"], v["pm25"] = a.EAQI, a.PM25
		}
		if len(a.PollenPeaks) > 0 || a.PollenSum > 0 {
			v["pollen"] = a.PollenSum
		}
		pollen(v, a.PollenPeaks)
	}
	if f.StormLevel != nil {
		v["geomagnetic_g"] = float64(*f.StormLevel)
	}
	if kp, known := f.ForecastKp(); known {
		v["kp"] = kp
	}
	return v
}

func weather(v map[string]float64, w *model.ForecastWeather) {
	v["temp_min"], v["temp_max"], v["temp_mean"] = w.TempMin, w.TempMax, (w.TempMax+w.TempMin)/2
	v["precip"], v["wind"], v["uv"] = w.PrecipSum, w.WindMax, w.UVMax
	if w.HumidityMean > 0 {
		v["humidity"] = w.HumidityMean
	}
	if w.DaylightKnown || w.DaylightSeconds > 0 {
		v["daylight"] = w.DaylightSeconds / 3600
	}
	if l, h := w.PressureMinMSL, w.PressureMaxMSL; l > 0 && h >= l {
		v["pressure_min"], v["pressure_max"], v["pressure_mean"], v["pressure_range"] = l, h, (l+h)/2, h-l
	}
	if e := w.Exposure; e != nil {
		for key, p := range map[string]*float64{"apparent": e.Apparent, "apparent_peak": e.ApparentPeak, "night_temp": e.Night, "sunshine": e.Sunshine, "cloud": e.Cloud} {
			if p != nil {
				v[key] = *p
			}
		}
		v["rain_hours"], v["gusts"], v["fog_hours"] = e.RainHours, e.Gust, e.FogHours
		if e.ChangeKnown || e.TempChange > 0 {
			v["temperature_change"] = e.TempChange
		}
		if e.ChangeKnown || e.PriorStress > 0 {
			v["prior_stress"] = float64(e.PriorStress)
		}
		for i, k := range [...]string{"pressure_change_3h", "pressure_change_6h", "pressure_change_12h", "pressure_change_24h"} {
			if e.PressureKnown || e.Pressure[i] > 0 {
				v[k] = e.Pressure[i]
			}
		}
	}
}

func airMeans(v, means map[string]float64) {
	for _, key := range []string{"eaqi", "pm25", "pm10", "ozone", "no2", "so2", "co", "dust"} {
		if x, ok := means[key]; ok {
			v[key] = x
		}
	}
}

func pollen(v map[string]float64, p map[string]float64) {
	for _, plant := range [...]string{"alder", "birch", "grass", "ragweed"} {
		if x, ok := p[plant]; ok && x >= 0 {
			peak(v, "pollen_"+plant, x)
		}
	}
}

func peak(v map[string]float64, key string, x float64) {
	if old, ok := v[key]; !ok || x > old {
		v[key] = x
	}
}

// Accumulator consumes local-hour snapshots in chronological order.
// Already-daily fields use their latest available estimate. Point readings
// are averaged or reduced to peaks, never summed across repeated reports.
type Accumulator struct {
	values map[string]float64
	counts map[string]int
}

func (a *Accumulator) mean(k string, x float64) {
	a.counts[k]++
	a.values[k] += (x - a.values[k]) / float64(a.counts[k])
}

func (a *Accumulator) Add(c *model.Conditions) {
	if a.values == nil {
		a.values = map[string]float64{}
		a.counts = map[string]int{}
	}
	v := a.values
	if c.DayIndex != nil {
		v["day_index"] = c.DayIndex.Score
	}
	if w := c.Weather; w != nil {
		weather(v, &model.ForecastWeather{
			TempMin: w.TempMin, TempMax: w.TempMax, HumidityMean: w.HumidityMean,
			PressureMinMSL: w.PressureMinMSL, PressureMaxMSL: w.PressureMaxMSL,
			WindMax: w.WindMax, PrecipSum: w.PrecipSum, UVMax: w.UVMax, Exposure: w.Exposure,
			DaylightKnown: w.DaylightKnown, DaylightSeconds: w.DaylightSeconds,
		})
		if w.TempMin == 0 && w.TempMax == 0 && w.Temperature != 0 {
			delete(v, "temp_min")
			delete(v, "temp_max")
			a.mean("observed_temp", w.Temperature)
			v["temp_mean"] = v["observed_temp"]
		}
		if w.HumidityMean <= 0 && w.Humidity > 0 {
			a.mean("humidity", w.Humidity)
		}
		if w.PressureMinMSL <= 0 && w.PressureMSL > 0 {
			a.mean("pressure_mean", w.PressureMSL)
		}
		// Backfilled noon rows use the sea-level midpoint as a placeholder
		// for surface pressure and do not have a measured wind direction.
		if !c.FetchedAt.IsZero() && w.SurfacePressure > 0 {
			a.mean("surface_pressure", w.SurfacePressure)
		}
		if w.Exposure == nil {
			if w.ApparentTemp != 0 {
				a.mean("apparent", w.ApparentTemp)
			}
			peak(v, "gusts", w.WindGusts)
			peak(v, "pressure_change_3h", math.Abs(w.PressureTrend3h))
		}
		if !c.FetchedAt.IsZero() && w.WindSpeed > 0 {
			rad := w.WindDirection * math.Pi / 180
			a.mean("wind_north", w.WindSpeed*math.Cos(rad))
			a.mean("wind_east", w.WindSpeed*math.Sin(rad))
		}
		if w.PrecipSum == 0 && w.Precipitation > 0 {
			v["precip"] = w.Precipitation
		}
		if w.UVMax == 0 && w.UVIndex > 0 {
			v["uv"] = w.UVIndex
		}
		if w.WindMax == 0 && w.WindSpeed > 0 {
			v["wind"] = w.WindSpeed
		}
		if w.WeatherCode >= 95 && w.WeatherCode <= 99 {
			v["thunderstorm"] = 1
		} else {
			peak(v, "thunderstorm", 0)
		}
	}
	if n := c.Climate; n != nil {
		if n.NormalPressure > 0 {
			v["normal_pressure"] = n.NormalPressure
		}
		v["normal_temp"] = n.NormalTempC
	}
	if q := c.AirQuality; q != nil {
		if q.AirMeans != nil {
			airMeans(v, q.AirMeans)
		} else {
			if q.DayEAQI > 0 {
				v["eaqi"] = q.DayEAQI
			} else {
				a.mean("eaqi", q.EuropeanAQI)
			}
			if q.DayPM25 > 0 {
				v["pm25"] = q.DayPM25
			} else {
				a.mean("pm25", q.PM25)
			}
		}
		if len(q.PollenPeaks) > 0 || len(q.Pollen) > 0 || q.DayPollenMax > 0 {
			total := 0.
			for _, key := range []string{"alder", "birch", "grass", "ragweed", "daily_sum", "day_max"} {
				total += q.Pollen[key]
			}
			peak(v, "pollen", max(q.DayPollenMax, total))
		}
		pollen(v, q.Pollen)
		pollen(v, q.PollenPeaks)
		// Older snapshots have no per-pollutant daily means.
		if q.AirMeans == nil && (!c.FetchedAt.IsZero() || q.PM10+q.Ozone+q.NO2+q.SO2+q.CO+q.Dust > 0) {
			a.mean("pm10", q.PM10)
			a.mean("ozone", q.Ozone)
			a.mean("no2", q.NO2)
			a.mean("so2", q.SO2)
			a.mean("co", q.CO)
			a.mean("dust", q.Dust)
		}
	}
	if st := c.StationAQ; st != nil {
		for _, key := range [...]string{"pm25", "pm10", "o3", "no2", "so2", "co"} {
			if x, ok := st.Values[key]; ok {
				a.mean("station_"+key, x)
			}
		}
	}
	if sw := c.SpaceWeather; sw != nil {
		a.space(sw)
	}
	if fires := c.Fires; fires != nil {
		peak(v, "fire_count", float64(fires.Count))
		peak(v, "fire_frp", fires.MaxFRP)
		for _, f := range fires.Fires {
			peak(v, "fire_brightness", f.BrightTi4)
		}
		if fires.Count > 0 {
			a.nearest("fire_distance_km", fires.NearestKm)
		}
	}
	if q := c.Seismic; q != nil {
		peak(v, "quake_count", float64(len(q.Events)))
		for _, e := range q.Events {
			peak(v, "quake_magnitude", e.Magnitude)
			a.nearest("quake_distance_km", e.DistanceKm)
			a.nearest("quake_depth_km", e.DepthKm)
		}
	}
	if astro := c.Astro; astro != nil {
		v["moon_illumination"] = astro.MoonIllumination
	}
}

func (a *Accumulator) nearest(key string, x float64) {
	if old, ok := a.values[key]; !ok || x < old {
		a.values[key] = x
	}
}

func (a *Accumulator) space(sw *model.SpaceWeather) {
	v := a.values
	if x := sw.KpLatest; x != nil {
		a.mean("kp", x.Kp)
		peak(v, "kp_max", x.Kp)
	}
	if x := sw.IPG; x != nil {
		peak(v, "ipg_kp", float64(x.Magnetic.Kp))
		peak(v, "ipg_particles", float64(x.Particles.Ball))
		peak(v, "ipg_xray", float64(x.Xray.Ball))
	}
	if x := sw.Scales; x != nil {
		peak(v, "geomagnetic_g", float64(x.Magnetic))
		peak(v, "radiation_s", float64(x.Radiation))
		peak(v, "radio_r", float64(x.Radio))
	}
	if x := sw.Xray; x != nil {
		a.mean("xray_flux", x.Flux)
		v["xray_peak_24h"] = x.Peak
	}
	if x := sw.Protons; x != nil {
		a.mean("proton_flux", x.Flux)
		v["proton_peak_24h"] = x.Peak
	}
	if x := sw.Flares; x != nil {
		v["flare_count_24h"] = float64(x.Count)
		delete(v, "flare_peak_24h")
		if x.Strongest != nil {
			v["flare_peak_24h"] = x.Strongest.Flux
		}
	}
}

// Values returns the accumulated predictors. Start a new accumulator per day.
func (a *Accumulator) Values() map[string]float64 { return a.values }
