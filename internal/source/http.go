package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client — общий HTTP-клиент с таймаутом для всех внешних источников.
type Client struct {
	http      *http.Client
	firmsKey  string // NASA FIRMS MAP_KEY, пусто = источник выключен
	openaqKey string // OpenAQ API key, пусто = источник выключен
}

func NewClient(timeout time.Duration) *Client {
	return &Client{http: &http.Client{Timeout: timeout}}
}

// doGet — GET с контекстом и опциональными заголовками, возвращает тело.
func doGet(ctx context.Context, hc *http.Client, endpoint string, hdr map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid source URL")
	}
	req.Header.Set("User-Agent", "personal-status-predictor/1.0")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if requestErr, ok := err.(*url.Error); ok {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("request to %s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s: status %d", req.URL.Host, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// getJSON делает GET с контекстом и декодирует JSON в dst.
func getJSON(ctx context.Context, hc *http.Client, url string, dst any) error {
	return getJSONHdr(ctx, hc, url, nil, dst)
}

// getJSONHdr — getJSON с дополнительными заголовками (например, X-API-Key).
func getJSONHdr(ctx context.Context, hc *http.Client, url string, hdr map[string]string, dst any) error {
	body, err := doGet(ctx, hc, url, hdr)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode source JSON: %w", err)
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
