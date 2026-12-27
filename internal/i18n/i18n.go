// Package i18n — локализация ответов API.
//
// Подход рассчитан на международный масштаб:
//   - языковые коды BCP-47 (первичный подтег: "ru-RU" → "ru");
//   - все ошибки API — машины: {"error":{"code":"user_not_found","message":"…"}};
//     code стабилен для программ, message локализуется;
//   - факторы индекса качества дня в ответе — стабильные идентификаторы
//     (pressure_deviation, smoke, …), их подписи отдаются каталогом
//     GET /api/v1/i18n?lang=ru — клиент рендерит на любом языке;
//   - новый язык = один файл каталога + одна строка в catalogs.
package i18n

import (
	"strings"
)

// Default — язык ответа, если ничего не удалось согласовать.
const Default = "en"

// Supported — языки, для которых есть каталоги.
func Supported() []string { return []string{"en", "ru"} }

// IsSupported — точный код языка есть в каталогах.
func IsSupported(lang string) bool {
	_, ok := catalogs[normalize(lang)]
	return ok
}

// Catalog — локализованные строки одного языка.
type Catalog struct {
	Language   string            `json:"language"`
	Messages   map[string]string `json:"messages"`   // коды ошибок API
	Factors    map[string]string `json:"factors"`    // подписи факторов индекса дня
	Features   map[string]string `json:"features"`   // подписи признаков личной модели (профиль триггеров)
	Confidence map[string]string `json:"confidence"` // подписи уровней уверенности прогноза
}

// Get — каталог по коду языка; неизвестный язык → английский.
func Get(lang string) Catalog {
	c, ok := catalogs[normalize(lang)]
	if !ok {
		c = catalogs[Default]
	}
	return c
}

// Message — локализованное сообщение по коду; неизвестный код отдаётся как есть.
func Message(lang, code string) string {
	c := Get(lang)
	if m, ok := c.Messages[code]; ok {
		return m
	}
	return code
}

// FactorLabel — подпись фактора индекса по идентификатору.
func FactorLabel(lang, id string) string {
	c := Get(lang)
	if m, ok := c.Factors[id]; ok {
		return m
	}
	return id
}

// FeatureLabel — подпись признака личной модели по идентификатору.
func FeatureLabel(lang, id string) string {
	c := Get(lang)
	if m, ok := c.Features[id]; ok {
		return m
	}
	return id
}

// normalize — BCP-47 → первичный подтег: "ru-RU" → "ru", "EN-us" → "en".
func normalize(tag string) string {
	tag = strings.TrimSpace(strings.ToLower(tag))
	if tag == "" {
		return ""
	}
	if i := strings.IndexAny(tag, "-_"); i > 0 {
		tag = tag[:i]
	}
	return tag
}

// Negotiate — выбор языка из заголовка Accept-Language
// ("ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7,*;q=0.5").
// Перебираем записи в порядке приоритета: первая, чей язык
// поддерживается, выигрывает; "*" и пустой заголовок → Default.
func Negotiate(acceptLanguage string) string {
	if strings.TrimSpace(acceptLanguage) == "" {
		return Default
	}
	best := ""
	bestQ := -1.0
	for _, part := range strings.Split(acceptLanguage, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lang := part
		q := 1.0
		if i := strings.Index(part, ";"); i >= 0 {
			lang = strings.TrimSpace(part[:i])
			for _, p := range strings.Split(part[i+1:], ";") {
				p = strings.TrimSpace(p)
				if strings.HasPrefix(p, "q=") {
					q = parseQ(p[2:])
				}
			}
		}
		if q <= 0 {
			continue
		}
		if lang == "*" {
			if best == "" && q > bestQ {
				best, bestQ = Default, q
			}
			continue
		}
		n := normalize(lang)
		if IsSupported(n) && q > bestQ {
			best, bestQ = n, q
		}
	}
	if best == "" {
		return Default
	}
	return best
}

// parseQ — дробное число качества без strconv (0..1, мусор → 0).
func parseQ(s string) float64 {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0
	}
	intPart := 0.0
	i := 0
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		intPart = intPart*10 + float64(s[i]-'0')
	}
	if i == 0 {
		// короткая запись вида ".5" допустима; прочий мусор ("abc", "") → 0
		if !(i < len(s) && s[i] == '.') {
			return 0
		}
	}
	frac := 0.0
	scale := 0.1
	if i < len(s) && s[i] == '.' {
		for j := i + 1; j < len(s) && s[j] >= '0' && s[j] <= '9'; j++ {
			frac += float64(s[j]-'0') * scale
			scale /= 10
		}
	}
	v := intPart + frac
	if v > 1 {
		v = 1
	}
	return v
}

// catalogs — все языковые каталоги. Новый язык: добавить запись сюда.
var catalogs = map[string]Catalog{
	"en": {
		Language: "en",
		Messages: map[string]string{
			"invalid_json":             "invalid JSON body",
			"invalid_id":               "invalid user id",
			"name_required":            "name is required",
			"invalid_coords":           "latitude must be in [-90,90], longitude in [-180,180]",
			"user_not_found":           "user not found",
			"value_range":              "value must be in [0,100]",
			"rating_not_found":         "rating not found",
			"limit_range":              "limit must be in [1,1000]",
			"rated_at_invalid":         "rated_at must be RFC3339",
			"rated_for_invalid":        "rated_for must be YYYY-MM-DD (today or yesterday)",
			"request_id_invalid":       "request_id must be at most 128 characters",
			"telegram_code_invalid":    "Telegram link code is invalid or expired",
			"from_invalid":             "from must be RFC3339",
			"to_invalid":               "to must be RFC3339",
			"point_required":           "pass user_id or both lat and lon",
			"forecast_failed":          "forecast sources are unavailable",
			"internal":                 "internal error",
			"locale_invalid":           "unsupported locale",
			"auth_required":            "API token required (Authorization: Bearer <token> or X-API-Key header)",
			"forbidden":                "this token has no access to this user",
			"rate_limited":             "too many requests, slow down",
			"invalid_checklist":        "Provide a date in the last 730 days and a list of distinct supported symptoms. Use [] for none.",
			"symptom_consent":          "Explicit consent is required to store and analyze the checklist.",
			"history_days_range":       "days must be in [1,730]",
			"days_range":               "days must be in [1, backfill limit]",
			"hour_range":               "hour must be in [0,23]",
			"webhook_invalid":          "webhook_url must be a valid http(s) URL",
			"webhook_required":         "webhook_url is required to enable the digest",
			"profile_low_data":         "not enough ratings yet: rate at least 5 days for a personal profile",
			"export_bad_format":        "format must be json or csv",
			"digest_prompt":            "How did you feel physically yesterday? Rate 0-100 via POST /ratings.",
			"birth_date_invalid":       "birth_date must be YYYY-MM-DD",
			"horoscope_no_birth_date":  "no birth date set: pass birth_date via PATCH /users/{id} or use ?sign=",
			"horoscope_bad_sign":       "sign must be one of the 12 zodiac sign names (lowercase)",
			"horoscope_failed":         "horoscope source is unavailable",
			"email_invalid":            "invalid email address",
			"email_required":           "email is required together with a password",
			"password_too_short":       "password must be at least 8 characters",
			"password_too_long":        "password must be at most 72 bytes",
			"password_required":        "new password is required",
			"email_taken":              "email is already registered",
			"invalid_credentials":      "invalid email or password",
			"invalid_current_password": "current password is incorrect",
			"oauth_provider_unknown":   "unknown OAuth provider",
			"oauth_provider_disabled":  "OAuth provider is not configured",
			"oauth_flow_not_found":     "OAuth flow not found",
			"oauth_expired":            "OAuth session expired, start again",
			"oauth_state_invalid":      "invalid or expired OAuth state",
			"oauth_denied":             "access denied by the provider",
			"oauth_exchange_failed":    "failed to exchange the authorization code",
			"oauth_profile_failed":     "failed to fetch the profile from the provider",
			"oauth_already_linked":     "this provider account is already linked",
			"oauth_not_linked":         "provider is not linked to this user",
			"oauth_unlink_last_method": "cannot unlink the last sign-in method: set a password first",
			"location_required":        "location is not set: pass latitude and longitude via PATCH /api/v1/users/{id}",
		},
		Features: map[string]string{
			"day_index":          "day quality index",
			"temp_mean":          "temperature",
			"pressure_dev":       "barometric pressure",
			"precip":             "precipitation",
			"wind":               "wind",
			"uv":                 "UV index",
			"daylight":           "daylight hours",
			"eaqi":               "air quality (EAQI)",
			"pm2_5":              "fine particulate matter (PM2.5)",
			"pollen":             "pollen",
			"kp":                 "geomagnetic activity (Kp)",
			"temperature_change": "temperature change",
			"rain_hours":         "rain duration",
			"gusts":              "wind gusts",
			"pressure_trend":     "pressure change",
			"moon_illum":         "moon illumination",
			"retro_count":        "retrograde planets",
			"aspects":            "planetary aspects",
			"stress_aspects":     "stressful aspects (squares, oppositions)",
		},
		Factors: map[string]string{
			"temperature_change":    "temperature change",
			"rain_hours":            "rain duration",
			"gusts":                 "wind gusts",
			"warm_night":            "warm night",
			"low_sun":               "little sunshine",
			"cloud_cover":           "cloud cover",
			"fog":                   "low visibility",
			"damp_wind":             "cold humid wind",
			"persistent_load":       "consecutive adverse days",
			"extreme_load":          "extreme conditions",
			"pressure_deviation":    "barometric pressure far from normal",
			"pressure_trend":        "pressure change",
			"cold":                  "cold conditions",
			"heat":                  "severe heat",
			"dry_air":               "dry air",
			"humid_air":             "humid air",
			"wind":                  "wind",
			"uv":                    "UV index",
			"short_daylight":        "short daylight hours",
			"precipitation":         "precipitation",
			"precip":                "precipitation",
			"air_quality":           "poor air quality",
			"pm2_5":                 "fine particulate matter (PM2.5)",
			"pollen":                "high pollen concentration",
			"geomagnetic_kp":        "geomagnetic storm (Kp index)",
			"solar_xray":            "strong solar X-ray flare",
			"seismic":               "significant earthquakes nearby",
			"smoke":                 "smoke from nearby fires",
			"bias":                  "personal baseline",
			"pressure_dev_user":     "pressure vs personal norm",
			"temp_dev_climate":      "temperature vs climate norm",
			"humidity_dev":          "humidity deviation",
			"pm25_dev":              "PM2.5 vs personal norm",
			"eaqi_dev":              "air quality deviation",
			"pollen_dev":            "pollen vs personal norm",
			"kp_dev":                "geomagnetic deviation",
			"pressure_change_1d":    "1-day pressure change",
			"kp_1d":                 "yesterday's Kp",
			"pm25_3d":               "3-day average PM2.5",
			"temperature_change_3d": "3-day temperature change",
			"stress_1d":             "yesterday's stress",
			"fatigue_1d":            "yesterday's fatigue",
			"physical_activity_1d":  "yesterday's activity",
			"mood_1d":               "yesterday's mood",
			"personal_level":        "personal wellbeing baseline",
			"index_sensitivity":     "sensitivity to day index",
		},
		Confidence: map[string]string{
			"very_low": "very low (not enough personal data)",
			"low":      "low (a few personal ratings)",
			"medium":   "medium (personal model is learning)",
			"high":     "high (personal model trained)",
		},
	},
	"ru": {
		Language: "ru",
		Messages: map[string]string{
			"invalid_json":             "некорректное JSON-тело запроса",
			"invalid_id":               "некорректный идентификатор пользователя",
			"name_required":            "не указано имя",
			"invalid_coords":           "ширина должна быть в [-90,90], долгота в [-180,180]",
			"user_not_found":           "пользователь не найден",
			"value_range":              "оценка должна быть в диапазоне [0,100]",
			"rating_not_found":         "оценка не найдена",
			"limit_range":              "limit должен быть в [1,1000]",
			"rated_at_invalid":         "rated_at должен быть в формате RFC3339",
			"rated_for_invalid":        "rated_for должен быть датой YYYY-MM-DD (сегодня или вчера)",
			"request_id_invalid":       "request_id должен быть не длиннее 128 символов",
			"telegram_code_invalid":    "код привязки Telegram неверный или истёк",
			"from_invalid":             "from должен быть в формате RFC3339",
			"to_invalid":               "to должен быть в формате RFC3339",
			"point_required":           "передайте user_id или пару lat и lon",
			"forecast_failed":          "источники прогноза недоступны",
			"internal":                 "внутренняя ошибка",
			"locale_invalid":           "неподдерживаемая локаль",
			"auth_required":            "требуется API-токен (заголовок Authorization: Bearer <token> или X-API-Key)",
			"forbidden":                "этот токен не имеет доступа к данному пользователю",
			"rate_limited":             "слишком много запросов, притормозите",
			"invalid_checklist":        "Укажите дату за последние 730 дней и список симптомов из справочника без повторов. Если симптомов нет, передайте [].",
			"symptom_consent":          "Для хранения и анализа отметок нужно явное согласие.",
			"history_days_range":       "days должен быть в [1,730]",
			"days_range":               "days должен быть в [1, лимит backfill]",
			"hour_range":               "hour должен быть в [0,23]",
			"webhook_invalid":          "webhook_url должен быть корректным http(s)-адресом",
			"webhook_required":         "для включения дайджеста укажите webhook_url",
			"profile_low_data":         "ещё мало оценок: оцените минимум 5 дней для личного профиля",
			"export_bad_format":        "format должен быть json или csv",
			"digest_prompt":            "Как вы физически чувствовали себя вчера? Оцените 0-100 через POST /ratings.",
			"birth_date_invalid":       "birth_date должен быть в формате YYYY-MM-DD",
			"horoscope_no_birth_date":  "дата рождения не задана: передайте birth_date через PATCH /users/{id} или используйте ?sign=",
			"horoscope_bad_sign":       "sign должен быть названием одного из 12 знаков (в нижнем регистре)",
			"horoscope_failed":         "источник гороскопов недоступен",
			"email_invalid":            "некорректный email",
			"email_required":           "укажите email вместе с паролем",
			"password_too_short":       "пароль должен быть не короче 8 символов",
			"password_too_long":        "пароль должен быть не длиннее 72 байт",
			"password_required":        "укажите новый пароль",
			"email_taken":              "email уже зарегистрирован",
			"invalid_credentials":      "неверный email или пароль",
			"invalid_current_password": "текущий пароль неверный",
			"oauth_provider_unknown":   "неизвестный OAuth-провайдер",
			"oauth_provider_disabled":  "OAuth-провайдер не настроен",
			"oauth_flow_not_found":     "OAuth-сессия не найдена",
			"oauth_expired":            "OAuth-сессия истекла, начните заново",
			"oauth_state_invalid":      "некорректный или истёкший state OAuth",
			"oauth_denied":             "доступ запрещён провайдером",
			"oauth_exchange_failed":    "не удалось обменять код авторизации",
			"oauth_profile_failed":     "не удалось получить профиль у провайдера",
			"oauth_already_linked":     "этот аккаунт провайдера уже привязан",
			"oauth_not_linked":         "провайдер не привязан к этому пользователю",
			"oauth_unlink_last_method": "нельзя отвязать последний способ входа: сначала задайте пароль",
			"location_required":        "локация не задана: передайте latitude и longitude через PATCH /api/v1/users/{id}",
		},
		Features: map[string]string{
			"day_index":          "индекс качества дня",
			"temp_mean":          "температура",
			"pressure_dev":       "атмосферное давление",
			"precip":             "осадки",
			"wind":               "ветер",
			"uv":                 "УФ-индекс",
			"daylight":           "продолжительность светового дня",
			"eaqi":               "качество воздуха (EAQI)",
			"pm2_5":              "мелкодисперсные частицы (PM2.5)",
			"pollen":             "пыльца",
			"kp":                 "геомагнитная активность (Kp)",
			"temperature_change": "изменение температуры за сутки",
			"rain_hours":         "длительность осадков",
			"gusts":              "порывы ветра",
			"pressure_trend":     "перепад давления",
			"moon_illum":         "освещённость Луны",
			"retro_count":        "ретроградные планеты",
			"aspects":            "аспекты планет",
			"stress_aspects":     "стресс-аспекты (квадраты, оппозиции)",
		},
		Factors: map[string]string{
			"temperature_change":    "изменение температуры за сутки",
			"rain_hours":            "длительность осадков",
			"gusts":                 "порывы ветра",
			"warm_night":            "тёплая ночь",
			"low_sun":               "мало солнечного света",
			"cloud_cover":           "облачность",
			"fog":                   "низкая видимость",
			"damp_wind":             "холодный влажный ветер",
			"persistent_load":       "несколько неблагоприятных дней подряд",
			"extreme_load":          "экстремальные условия",
			"pressure_deviation":    "атмосферное давление далеко от нормы",
			"pressure_trend":        "перепад давления",
			"cold":                  "холод",
			"heat":                  "сильная жара",
			"dry_air":               "сухой воздух",
			"humid_air":             "влажный воздух",
			"wind":                  "ветер",
			"uv":                    "УФ-индекс",
			"short_daylight":        "короткий световой день",
			"precipitation":         "осадки",
			"precip":                "осадки",
			"air_quality":           "плохое качество воздуха",
			"pm2_5":                 "мелкодисперсные частицы (PM2.5)",
			"pollen":                "высокая концентрация пыльцы",
			"geomagnetic_kp":        "геомагнитная буря (индекс Kp)",
			"solar_xray":            "мощная рентгеновская вспышка на Солнце",
			"seismic":               "значительные землетрясения рядом",
			"smoke":                 "дым от ближайших пожаров",
			"bias":                  "личная база",
			"pressure_dev_user":     "отклонение давления от личной нормы",
			"temp_dev_climate":      "отклонение температуры от климатической нормы",
			"humidity_dev":          "отклонение влажности от нейтральной",
			"pm25_dev":              "отклонение PM2.5 от личной нормы",
			"eaqi_dev":              "отклонение качества воздуха",
			"pollen_dev":            "отклонение пыльцы от личной нормы",
			"kp_dev":                "отклонение геомагнитной активности",
			"pressure_change_1d":    "изменение давления за сутки",
			"kp_1d":                 "геомагнитная активность за вчера",
			"pm25_3d":               "средний PM2.5 за 3 дня",
			"temperature_change_3d": "изменение температуры за 3 дня",
			"stress_1d":             "стресс за вчера",
			"fatigue_1d":            "усталость за вчера",
			"physical_activity_1d":  "физическая активность за вчера",
			"mood_1d":               "настроение за вчера",
			"personal_level":        "личный уровень самочувствия",
			"index_sensitivity":     "личная чувствительность к индексу",
		},
		Confidence: map[string]string{
			"very_low": "очень низкая (мало личных данных)",
			"low":      "низкая (несколько личных оценок)",
			"medium":   "средняя (личная модель учится)",
			"high":     "высокая (личная модель обучена)",
		},
	},
}
