-- 006: дневные rollup-агрегаты условий + день, к которому относится оценка.
--
-- day_conditions — долговременное хранилище «дневного ключа»: агрегаты
-- всех снапшотов одного локального дня пользователя (средние/min/max/суммы)
-- и индекс качества этого дня. Retention сырых observations её не трогает:
-- здесь живут персональные нормы, а не оперативные данные.
--
-- ratings.rated_for — день, к которому ОТНОСИТСЯ оценка (утренний бот
-- оценивает «за вчера»); rated_on остаётся днём подачи, UNIQUE не меняется.
-- Nullable — для будущих сценариев «неизвестного» дня.

CREATE TABLE IF NOT EXISTS day_conditions (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    local_day DATE NOT NULL,
    n_obs INT NOT NULL DEFAULT 0,
    temp_mean DOUBLE PRECISION, temp_min DOUBLE PRECISION, temp_max DOUBLE PRECISION,
    pressure_mean DOUBLE PRECISION, pressure_min DOUBLE PRECISION, pressure_max DOUBLE PRECISION,
    humidity_mean DOUBLE PRECISION, uv_max DOUBLE PRECISION, wind_max DOUBLE PRECISION,
    precip_sum DOUBLE PRECISION, eaqi_mean DOUBLE PRECISION, pm25_mean DOUBLE PRECISION,
    pollen_max DOUBLE PRECISION, kp_max DOUBLE PRECISION, daylight_h DOUBLE PRECISION,
    day_index INT,
    UNIQUE (user_id, local_day)
);

CREATE INDEX IF NOT EXISTS idx_day_conditions_user_day ON day_conditions (user_id, local_day DESC);

ALTER TABLE ratings ADD COLUMN IF NOT EXISTS rated_for DATE;
UPDATE ratings SET rated_for = rated_on WHERE rated_for IS NULL;
