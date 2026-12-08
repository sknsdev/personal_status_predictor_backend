package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/astro"
	"psp/internal/metrics"
	"psp/internal/model"
)

// horoscope.go — тексты ежедневных гороскопов (freehoroscopeapi.com,
// без ключа). Позиции планет мы считаем локально (internal/astro),
// а тексты берём готовые — они и есть «предсказание» для сверки
// с реальным самочувствием пользователя.

const horoscopeURL = "https://freehoroscopeapi.com/api/v1/get-horoscope/daily?sign=%s"

// FetchHoroscope — ежедневный гороскоп для знака (lowercase, 12 вариантов).
func (c *Client) FetchHoroscope(ctx context.Context, sign string) (*model.Horoscope, error) {
	var resp struct {
		Data struct {
			Date      string `json:"date"`
			Period    string `json:"period"`
			Sign      string `json:"sign"`
			Horoscope string `json:"horoscope"`
		} `json:"data"`
	}
	if err := getJSON(ctx, c.http, fmt.Sprintf(horoscopeURL, sign), &resp); err != nil {
		return nil, err
	}
	if resp.Data.Horoscope == "" {
		return nil, fmt.Errorf("horoscope: empty response for %s", sign)
	}
	return &model.Horoscope{
		Sign:      sign,
		Date:      resp.Data.Date,
		Period:    resp.Data.Period,
		Horoscope: resp.Data.Horoscope,
	}, nil
}

// Horoscope — гороскоп на сегодня с кэшем «знак|дата» (агрегатор).
// Отказ источника — ошибка вызова (маршрут отдаёт horoscope_failed),
// поэтому TTL кэша короткий: после восстановления источник подхватится.
func (a *Aggregator) Horoscope(ctx context.Context, sign string) (*model.Horoscope, error) {
	key := sign + "|" + time.Now().UTC().Format("2006-01-02")
	return a.horoscopeCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.Horoscope, error) {
		h, err := a.client.FetchHoroscope(ctx, sign)
		metrics.ObserveSource("horoscope", err)
		return h, err
	})
}

// ValidSign — проверка имени знака для маршрутов API.
func ValidSign(sign string) bool { return astro.ValidSign(sign) }
