// Package metrics — Prometheus-метрики сервера.
//
// Единая точка определения коллекторов: HTTP-слой считает запросы и
// латентности по маршрутам, источники — походы и ошибки, кэши — попадания.
// Handler() отдаёт /metrics в формате Prometheus.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	// Requests — счётчик HTTP-запросов по маршруту и коду ответа.
	Requests = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "psp",
			Name:      "http_requests_total",
			Help:      "HTTP requests by route, method and status code",
		},
		[]string{"route", "method", "code"},
	)

	// Duration — гистограмма латентности HTTP-ответов.
	Duration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "psp",
			Name:      "http_duration_seconds",
			Help:      "HTTP request latency by route",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		},
		[]string{"route"},
	)

	// SourceFetches — походы к внешним источникам: ok или error.
	SourceFetches = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "psp",
			Name:      "source_fetches_total",
			Help:      "External source fetches by source and result",
		},
		[]string{"source", "result"},
	)

	// CacheLookups — попадания/промахи кэшей агрегатора.
	CacheLookups = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "psp",
			Name:      "cache_lookups_total",
			Help:      "Cache lookups by cache name and result (hit/miss)",
		},
		[]string{"cache", "result"},
	)

	CacheBackoff = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "psp",
			Name:      "cache_backoff_total",
			Help:      "Refreshes suppressed while a source is in retry backoff",
		},
		[]string{"cache"},
	)

	// SnapshotPass — длительность последнего прохода снапшотера.
	SnapshotPass = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "psp",
			Name:      "snapshot_last_pass_seconds",
			Help:      "Duration of the last snapshotter pass",
		},
	)

	// SnapshotUsers — пользователей, записанных за последний проход.
	SnapshotUsers = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "psp",
			Name:      "snapshot_users_last_pass",
			Help:      "Users snapshotted during the last pass",
		},
	)

	// DigestSent — отправленные вебхук-дайджесты.
	DigestSent = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "psp",
			Name:      "digest_sent_total",
			Help:      "Morning digest webhook deliveries by result",
		},
		[]string{"result"},
	)
)

func init() {
	prometheus.MustRegister(
		Requests, Duration, SourceFetches,
		CacheLookups, CacheBackoff, SnapshotPass, SnapshotUsers, DigestSent,
	)
}

// ObserveSource — учёт одного похода к источнику.
func ObserveSource(source string, err error) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	SourceFetches.WithLabelValues(source, result).Inc()
}

// ObserveCache counts new refreshes and successful reuse of cached or shared results.
func ObserveCache(name string, hit bool) {
	result := "miss"
	if hit {
		result = "hit"
	}
	CacheLookups.WithLabelValues(name, result).Inc()
}

func ObserveCacheBackoff(name string) { CacheBackoff.WithLabelValues(name).Inc() }

// ObserveRequest — учёт HTTP-запроса.
func ObserveRequest(route, method string, code int, d time.Duration) {
	Requests.WithLabelValues(route, method, itoa(code)).Inc()
	Duration.WithLabelValues(route).Observe(d.Seconds())
}

// ObserveDigest — учёт одной попытки доставки утреннего дайджеста.
func ObserveDigest(result string) { DigestSent.WithLabelValues(result).Inc() }

// Handler — экспозиция /metrics.
func Handler() http.Handler {
	return promhttp.Handler()
}

func itoa(v int) string {
	// без strconv ради минимального аптайма на горячем пути
	if v == 200 {
		return "200"
	}
	b := [8]byte{}
	i := len(b)
	for v > 0 && i > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}
