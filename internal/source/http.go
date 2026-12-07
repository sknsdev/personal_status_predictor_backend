package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Client — общий HTTP-клиент с таймаутом для всех внешних источников.
type Client struct {
	http *http.Client
}

func NewClient(timeout time.Duration) *Client {
	return &Client{http: &http.Client{Timeout: timeout}}
}

// getJSON делает GET с контекстом и декодирует JSON в dst.
func getJSON(ctx context.Context, hc *http.Client, url string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "personal-status-predictor/1.0")
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: status %d: %s", url, resp.StatusCode, string(body))
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}
	return nil
}

// fnum — компактное представление числа для URL.
func fnum(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// nearestIdx — индекс последнего элемента times, не позже nowN.
// times — наивные локальные строки Open-Meteo (layout "2006-01-02T15:04" или "2006-01-02").
func nearestIdx(times []string, nowN time.Time, layout string) int {
	idx := -1
	for i, ts := range times {
		t, err := time.Parse(layout, ts)
		if err != nil {
			continue
		}
		if t.After(nowN) {
			break
		}
		idx = i
	}
	return idx
}
