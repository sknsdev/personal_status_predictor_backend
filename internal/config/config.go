package config

import (
	"os"
	"strconv"
	"time"
)

// Config собирается из переменных окружения (префикс PSP_).
type Config struct {
	HTTPAddr         string        // PSP_HTTP_ADDR
	DBURL            string        // PSP_DB_URL
	HTTPTimeout      time.Duration // PSP_HTTP_TIMEOUT — таймаут запроса к одному источнику
	WeatherTTL       time.Duration // PSP_WEATHER_TTL — кэш погоды по ячейке сетки
	AQTTL            time.Duration // PSP_AQ_TTL — кэш качества воздуха
	GlobalTTL        time.Duration // PSP_GLOBAL_TTL — кэш геомагнитики/сейсмики (без привязки к точке)
	GridStep         float64       // PSP_GRID_STEP — шаг сетки кэша в градусах (0.05 ≈ 5.5 км)
	SnapshotInterval time.Duration // PSP_SNAPSHOT_INTERVAL — минимальный интервал записи снапшота в БД
	SeismicRadiusKm  float64       // PSP_SEISMIC_RADIUS_KM — радиус отбора землетрясений
	SeismicLimit     int           // PSP_SEISMIC_LIMIT — максимальное число событий в ответе
	ForecastTTL      time.Duration // PSP_FORECAST_TTL — кэш прогноза «завтра» по ячейке сетки
}

func str(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func dur(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	return def
}

func f64(key string, def float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return f
	}
	return def
}

func Load() Config {
	return Config{
		HTTPAddr:         str("PSP_HTTP_ADDR", ":8080"),
		DBURL:            str("PSP_DB_URL", "postgres://psp:psp@localhost:5432/psp?sslmode=disable"),
		HTTPTimeout:      dur("PSP_HTTP_TIMEOUT", 15*time.Second),
		WeatherTTL:       dur("PSP_WEATHER_TTL", 10*time.Minute),
		AQTTL:            dur("PSP_AQ_TTL", 30*time.Minute),
		GlobalTTL:        dur("PSP_GLOBAL_TTL", 15*time.Minute),
		GridStep:         f64("PSP_GRID_STEP", 0.05),
		SnapshotInterval: dur("PSP_SNAPSHOT_INTERVAL", 15*time.Minute),
		SeismicRadiusKm:  f64("PSP_SEISMIC_RADIUS_KM", 1000),
		SeismicLimit:     int(f64("PSP_SEISMIC_LIMIT", 10)),
		ForecastTTL:      dur("PSP_FORECAST_TTL", 30*time.Minute),
	}
}
