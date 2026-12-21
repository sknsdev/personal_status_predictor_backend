package cache

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"psp/internal/metrics"
)

// TTL — generic TTL-кэш с singleflight: параллельные запросы с одним ключом
// порождают ровно один поход к источнику, остальные ждут и переиспользуют результат.
// Именованный кэш (Named) репортит hit/miss в Prometheus.
type TTL[V any] struct {
	name  string // для метрик; "" = без метрик
	mu    sync.RWMutex
	ttl   time.Duration
	items map[string]entry[V]
	sf    singleflight.Group
}

type entry[V any] struct {
	val V
	exp time.Time
}

func New[V any](ttl time.Duration) *TTL[V] {
	return &TTL[V]{ttl: ttl, items: make(map[string]entry[V])}
}

// Named — кэш с именем для метрик hit/miss (psp_cache_lookups_total).
func Named[V any](name string, ttl time.Duration) *TTL[V] {
	c := New[V](ttl)
	c.name = name
	return c
}

func (c *TTL[V]) GetOrFetch(ctx context.Context, key string, fetch func(context.Context) (V, error)) (V, error) {
	return c.GetOrRefresh(ctx, key, nil, func(ctx context.Context, _ V) (V, error) {
		return fetch(ctx)
	})
}

// GetOrRefresh can invalidate a fresh entry and passes the last value to the
// refresh callback, including when that value has expired.
func (c *TTL[V]) GetOrRefresh(ctx context.Context, key string, valid func(V) bool, refresh func(context.Context, V) (V, error)) (V, error) {
	var zero V
	fresh := func(e entry[V], ok bool) bool {
		return ok && time.Now().Before(e.exp) && (valid == nil || valid(e.val))
	}

	// быстрый путь без блокировки на запись
	c.mu.RLock()
	e, ok := c.items[key]
	c.mu.RUnlock()
	if fresh(e, ok) {
		if c.name != "" {
			metrics.ObserveCache(c.name, true)
		}
		return e.val, nil
	}
	if c.name != "" {
		metrics.ObserveCache(c.name, false)
	}

	v, err, _ := c.sf.Do(key, func() (any, error) {
		// double-check: пока мы ждали flight, другой горутин мог уже записать значение
		c.mu.RLock()
		e, ok := c.items[key]
		c.mu.RUnlock()
		if fresh(e, ok) {
			return e.val, nil
		}

		val, err := refresh(ctx, e.val)
		if err != nil {
			return zero, err
		}
		c.mu.Lock()
		c.items[key] = entry[V]{val: val, exp: time.Now().Add(c.ttl)}
		c.mu.Unlock()
		return val, nil
	})
	if err != nil {
		return zero, err
	}
	return v.(V), nil
}
