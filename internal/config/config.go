package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config собирается из переменных окружения (префикс PSP_).
type Config struct {
	WeatherKit       WeatherKit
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
	FIRMSKey         string        // PSP_FIRMS_KEY — NASA FIRMS (пожары), пусто = источник выключен
	FireRadiusKm     float64       // PSP_FIRE_RADIUS_KM — радиус отбора пожаров
	FireLimit        int           // PSP_FIRE_LIMIT — максимум очагов в ответе
	FireTTL          time.Duration // PSP_FIRE_TTL — кэш пожаров по ячейке
	OpenAQKey        string        // PSP_OPENAQ_KEY — OpenAQ (станции AQ), пусто = источник выключен
	OpenAQRadiusM    int           // PSP_OPENAQ_RADIUS_M — радиус поиска станции
	SnapshotPoll     time.Duration // PSP_SNAPSHOT_POLL — период фонового снапшотинга всех пользователей
	SnapshotWorkers  int           // PSP_SNAPSHOT_WORKERS — параллельность фонового снапшотинга
	RateRPS          float64       // PSP_RATE_RPS — средний лимит запросов на ключ/IP
	RateBurst        int           // PSP_RATE_BURST — размер всплеска rate limiter'а
	RetentionDays    int           // PSP_RETENTION_DAYS — хранение сырых снапшотов, 0 = не удалять
	ClimateTTL       time.Duration // PSP_CLIMATE_TTL — кэш сезонных норм (климат не меняется быстро)
	ClimateYears     int           // PSP_CLIMATE_YEARS — окно ретроспективы для нормы (лет)
	DigestTick       time.Duration // PSP_DIGEST_TICK — период проверки вебхук-дайджестов
	BackfillMaxDays  int           // PSP_BACKFILL_MAX_DAYS — потолок backfill-запроса (лимит past_days Open-Meteo = 92)
	PprofAddr        string        // PSP_PPROF_ADDR — отдельный порт net/http/pprof, пусто = выключен
	AdminToken       string        // PSP_ADMIN_TOKEN — токен админ-API (маршруты /api/v1/admin/*), пусто = выключены
	// PublicURL — публичный адрес backend для OAuth redirect_uri
	// (PSP_PUBLIC_URL, без хвостового «/»).
	PublicURL string
	// OAuth-провайдеры. Провайдер включён, если заданы id и secret
	// (для VK достаточно client_id: secret опционален).
	YandexClientID     string // PSP_YANDEX_CLIENT_ID
	YandexClientSecret string // PSP_YANDEX_CLIENT_SECRET
	VKClientID         string // PSP_VK_CLIENT_ID
	VKClientSecret     string // PSP_VK_CLIENT_SECRET (опционален)
	GoogleClientID     string // PSP_GOOGLE_CLIENT_ID
	GoogleClientSecret string // PSP_GOOGLE_CLIENT_SECRET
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
	loadDotEnv(".env") // локальные ключи; переменные окружения имеют приоритет
	return Config{
		WeatherKit: WeatherKit{
			TeamID:       str("PSP_WEATHERKIT_TEAM_ID", ""),
			ServiceID:    str("PSP_WEATHERKIT_SERVICE_ID", ""),
			KeyID:        str("PSP_WEATHERKIT_KEY_ID", ""),
			KeyFile:      str("PSP_WEATHERKIT_KEY_FILE", ""),
			CountryCode:  str("PSP_WEATHERKIT_COUNTRY_CODE", ""),
			MonthlyLimit: int(f64("PSP_WEATHERKIT_MONTHLY_LIMIT", 475000)),
			TTL:          dur("PSP_WEATHERKIT_TTL", 30*time.Minute),
		},
		HTTPAddr:           str("PSP_HTTP_ADDR", ":8080"),
		DBURL:              str("PSP_DB_URL", "postgres://psp:psp@localhost:5432/psp?sslmode=disable"),
		HTTPTimeout:        dur("PSP_HTTP_TIMEOUT", 15*time.Second),
		WeatherTTL:         dur("PSP_WEATHER_TTL", 25*time.Minute),
		AQTTL:              dur("PSP_AQ_TTL", 30*time.Minute),
		GlobalTTL:          dur("PSP_GLOBAL_TTL", 25*time.Minute),
		GridStep:           f64("PSP_GRID_STEP", 0.05),
		SnapshotInterval:   dur("PSP_SNAPSHOT_INTERVAL", 15*time.Minute),
		SeismicRadiusKm:    f64("PSP_SEISMIC_RADIUS_KM", 1000),
		SeismicLimit:       int(f64("PSP_SEISMIC_LIMIT", 10)),
		ForecastTTL:        dur("PSP_FORECAST_TTL", 30*time.Minute),
		FIRMSKey:           str("PSP_FIRMS_KEY", ""),
		FireRadiusKm:       f64("PSP_FIRE_RADIUS_KM", 500),
		FireLimit:          int(f64("PSP_FIRE_LIMIT", 20)),
		FireTTL:            dur("PSP_FIRE_TTL", 30*time.Minute),
		OpenAQKey:          str("PSP_OPENAQ_KEY", ""),
		OpenAQRadiusM:      int(f64("PSP_OPENAQ_RADIUS_M", 25000)),
		SnapshotPoll:       dur("PSP_SNAPSHOT_POLL", 5*time.Minute),
		SnapshotWorkers:    int(f64("PSP_SNAPSHOT_WORKERS", 8)),
		RateRPS:            f64("PSP_RATE_RPS", 5),
		RateBurst:          int(f64("PSP_RATE_BURST", 20)),
		RetentionDays:      int(f64("PSP_RETENTION_DAYS", 0)),
		ClimateTTL:         dur("PSP_CLIMATE_TTL", 24*time.Hour),
		ClimateYears:       int(f64("PSP_CLIMATE_YEARS", 10)),
		DigestTick:         dur("PSP_DIGEST_TICK", 1*time.Minute),
		PprofAddr:          str("PSP_PPROF_ADDR", ""),
		BackfillMaxDays:    int(f64("PSP_BACKFILL_MAX_DAYS", 92)),
		AdminToken:         str("PSP_ADMIN_TOKEN", ""),
		PublicURL:          strings.TrimRight(str("PSP_PUBLIC_URL", "https://psp.fq3.ru"), "/"),
		YandexClientID:     str("PSP_YANDEX_CLIENT_ID", ""),
		YandexClientSecret: str("PSP_YANDEX_CLIENT_SECRET", ""),
		VKClientID:         str("PSP_VK_CLIENT_ID", ""),
		VKClientSecret:     str("PSP_VK_CLIENT_SECRET", ""),
		GoogleClientID:     str("PSP_GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret: str("PSP_GOOGLE_CLIENT_SECRET", ""),
	}
}

// loadDotEnv — минимальный загрузчик .env: KEY=VALUE построчно,
// уже установленные переменные окружения не перезаписывает.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return // нет файла — просто работаем с окружением
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k == "" {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}
