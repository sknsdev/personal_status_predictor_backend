package source

import (
	"context"
	"time"

	"psp/internal/cache"
	"psp/internal/metrics"
	"psp/internal/model"
)

// runtimeSource — внутренний контракт одного источника условий.
//
// run собирает значение для точки (через кэш источника) и возвращает
// функцию применения к model.Conditions; ошибка попадает в Errors
// под именем источника. warm прогревает глобальный кэш при старте
// сервера; для источников с сеточным кэшем — no-op (они прогреваются
// обычными запросами).
//
// Добавление нового источника = функция fetch + функция apply +
// одна строка в списке NewAggregator. Ни Conditions, ни кэши,
// ни обработчики трогать не нужно.
type runtimeSource interface {
	name() string
	run(ctx context.Context, a *Aggregator, lat, lon float64) (func(m *model.Conditions), error)
	warm(ctx context.Context, a *Aggregator)
}

// pointSource[V] — источник локальных условий с кэшем по ячейке сетки
// (погода, воздух, пожары, станционный AQ): соседние точки внутри ячейки
// получают один и тот же ответ.
type pointSource[V any] struct {
	n     string
	cache *cache.TTL[V]
	valid func(V) bool
	fetch func(ctx context.Context, c *Client, lat, lon float64) (V, error)
	apply func(m *model.Conditions, v V)
}

// newPointSource — обёртка fetch+apply в источник с сеточным кэшем.
func newPointSource[V any](
	name string,
	ttl time.Duration,
	fetch func(ctx context.Context, c *Client, lat, lon float64) (V, error),
	apply func(m *model.Conditions, v V),
) *pointSource[V] {
	return &pointSource[V]{n: name, cache: cache.Named[V](name, ttl), fetch: fetch, apply: apply}
}

func (p *pointSource[V]) name() string { return p.n }

func (p *pointSource[V]) run(ctx context.Context, a *Aggregator, lat, lon float64) (func(*model.Conditions), error) {
	v, err := p.load(ctx, a, lat, lon)
	if err != nil {
		return nil, err
	}
	return func(m *model.Conditions) { p.apply(m, v) }, nil
}

func (p *pointSource[V]) load(ctx context.Context, a *Aggregator, lat, lon float64) (V, error) {
	return p.cache.GetOrRefresh(ctx, a.gridKey(lat, lon), p.valid, func(ctx context.Context, _ V) (V, error) {
		val, ferr := p.fetch(ctx, a.client, lat, lon)
		metrics.ObserveSource(p.n, ferr)
		return val, ferr
	})
}

func (p *pointSource[V]) warm(context.Context, *Aggregator) {}

// globalSource[V] — источник глобальных условий (один ответ на весь мир:
// геомагнитика, сейсмичность). Значение кэшируется по имени источника,
// а применение получает lat/lon — например, для фильтрации землетрясений
// вокруг конкретной точки.
type globalSource[V any] struct {
	n             string
	cache         *cache.TTL[V]
	fetch         func(ctx context.Context, c *Client, lat, lon float64) (V, error)
	apply         func(m *model.Conditions, v V, lat, lon float64)
	valid         func(V) bool
	allowFallback func(V) bool
}

// newGlobalSource — обёртка fetch+apply в источник с глобальным кэшем.
func newGlobalSource[V any](
	name string,
	ttl time.Duration,
	fetch func(ctx context.Context, c *Client, lat, lon float64) (V, error),
	apply func(m *model.Conditions, v V, lat, lon float64),
) *globalSource[V] {
	return &globalSource[V]{n: name, cache: cache.Named[V](name, ttl), fetch: fetch, apply: apply}
}

func (g *globalSource[V]) name() string { return g.n }

func (g *globalSource[V]) load(ctx context.Context, a *Aggregator, lat, lon float64) (V, error) {
	v, err := g.cache.GetOrRefresh(ctx, g.n, g.valid, func(ctx context.Context, _ V) (V, error) {
		val, ferr := g.fetch(ctx, a.client, lat, lon)
		metrics.ObserveSource(g.n, ferr)
		return val, ferr
	})
	if err != nil && ctx.Err() == nil && g.allowFallback != nil {
		if previous := g.cache.LastValue(g.n); g.allowFallback(previous) {
			return previous, nil
		}
	}
	return v, err
}

func (g *globalSource[V]) run(ctx context.Context, a *Aggregator, lat, lon float64) (func(*model.Conditions), error) {
	v, err := g.load(ctx, a, lat, lon)
	if err != nil {
		return nil, err
	}
	return func(m *model.Conditions) { g.apply(m, v, lat, lon) }, nil
}

func (g *globalSource[V]) warm(ctx context.Context, a *Aggregator) {
	_, _ = g.load(ctx, a, 0, 0)
}
