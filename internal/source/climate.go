package source

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"psp/internal/cache"
	"psp/internal/model"
)

// climate.go — сезонные нормы для точки: многолетние средние температура
// и давление текущего месяца из архива ERA5 (Open-Meteo archive API).
//
// Зачем: индекс качества дня раньше штрафовал абсолютные значения
// (давление далеко от 1013 гПа, мороз ниже −5 °C). Для жителя Сингапура
// или Рейкьявика это бессмысленно: их «нормальный день» другой.
// Теперь норма — то, что типично для этой точки в этом месяце,
// и штрафуются отклонения от неё.
const climateArchiveURL = "https://archive-api.open-meteo.com/v1/archive"

// FetchClimateNormals — норма месяца для точки.
// years — глубина ретроспективы (например 10 лет); month — 1..12.
// Один запрос за весь диапазон лет, затем фильтруются только дни нужного месяца
// (архивный API принимает лишь непрерывные диапазоны дат).
func (c *Client) FetchClimateNormals(ctx context.Context, lat, lon float64, years int, month time.Month) (*model.ClimateNormals, error) {
	now := time.Now().UTC()
	thisYear := now.Year()
	if int(month) > int(now.Month()) {
		// будущий месяц в этом году ещё не случился — ретроспектива до прошлого года
		thisYear--
	}
	startYear := thisYear - years + 1
	if startYear < 1940 { // у ERA5 данные с 1940-01
		startYear = 1940
	}

	// архив не отдаёт будущие даты: конец диапазона — 31 декабря либо сегодня
	endDate := fmt.Sprintf("%04d-12-31", thisYear)
	if today := now.Format("2006-01-02"); today < endDate {
		endDate = today
	}
	// pressure_msl_mean, а не surface_pressure_mean: индекс качества дня
	// сравнивает норму с давлением, приведённым к уровню моря (PressureMSL
	// и pressure_msl_* в прогнозе). Для точки выше уровня моря поверхностное
	// давление занижено на ~10-15 гПа и давало бы ложное отклонение.
	url := fmt.Sprintf("%s?latitude=%s&longitude=%s&start_date=%04d-01-01&end_date=%s&daily=temperature_2m_mean,pressure_msl_mean&timezone=UTC",
		climateArchiveURL, fnum(lat), fnum(lon), startYear, endDate)
	var r struct {
		Daily struct {
			Time            []string  `json:"time"`
			TemperatureMean []float64 `json:"temperature_2m_mean"`
			PressureMSL     []float64 `json:"pressure_msl_mean"`
		} `json:"daily"`
	}
	if err := getJSON(ctx, c.http, url, &r); err != nil {
		return nil, err
	}

	var sumT, sumP float64
	var nT, nP int
	for i, day := range r.Daily.Time {
		// формат "2015-12-03" — месяц это второй компонент
		parts := strings.Split(day, "-")
		if len(parts) < 2 {
			continue
		}
		m, err := strconv.Atoi(parts[1])
		if err != nil || m != int(month) {
			continue
		}
		if i < len(r.Daily.TemperatureMean) && !math.IsNaN(r.Daily.TemperatureMean[i]) {
			sumT += r.Daily.TemperatureMean[i]
			nT++
		}
		if i < len(r.Daily.PressureMSL) && !math.IsNaN(r.Daily.PressureMSL[i]) {
			sumP += r.Daily.PressureMSL[i]
			nP++
		}
	}
	if nT == 0 || nP == 0 {
		return nil, fmt.Errorf("climate: empty archive for month %d", int(month))
	}
	return &model.ClimateNormals{
		Month:          int(month),
		Years:          thisYear - startYear + 1,
		NormalTempC:    math.Round(sumT/float64(nT)*10) / 10,
		NormalPressure: math.Round(sumP/float64(nP)*10) / 10, // гПа
	}, nil
}

// climateSource — источник сезонных норм: кэш по ячейке сетки и месяцу.
// Отказ архива НЕ портит ответ: норма просто отсутствует, и индекс дня
// считается по абсолютным порогам (как раньше). Чтобы один упавший запрос
// не повторялся на каждом вызове, ошибка кэшируется как nil на весь TTL.
type climateSource struct {
	cache *cache.TTL[*model.ClimateNormals]
	years int
}

func (s *climateSource) name() string { return "climate" }

func (s *climateSource) run(ctx context.Context, a *Aggregator, lat, lon float64) (func(*model.Conditions), error) {
	v := a.climateFor(ctx, lat, lon, time.Now().UTC().Month())
	return func(m *model.Conditions) { m.Climate = v }, nil
}

func (s *climateSource) warm(context.Context, *Aggregator) {} // прогревается первыми запросами
