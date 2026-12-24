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
	val     V
	exp     time.Time
	err     error
	retryAt time.Time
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

// LastValue returns the last successfully cached value, regardless of expiry.
func (c *TTL[V]) LastValue(key string) V {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.items[key].val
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
	report := func(hit bool) {
		if c.name != "" {
			metrics.ObserveCache(c.name, hit)
		}
	}

	// быстрый путь без блокировки на запись
	c.mu.RLock()
	e, ok := c.items[key]
	c.mu.RUnlock()
	if fresh(e, ok) {
		report(true)
		return e.val, nil
	}

	fetched := false
	v, err, _ := c.sf.Do(key, func() (any, error) {
		// double-check: пока мы ждали flight, другой горутин мог уже записать значение
		c.mu.RLock()
		e, ok := c.items[key]
		c.mu.RUnlock()
		if fresh(e, ok) {
			return e.val, nil
		}
		if time.Now().Before(e.retryAt) {
			if c.name != "" {
				metrics.ObserveCacheBackoff(c.name)
			}
			return zero, e.err
		}

		fetched = true
		report(false)
		val, err := refresh(ctx, e.val)
		if err != nil {
			if c.name != "" && c.ttl > 0 && ctx.Err() == nil {
				e.err = err
				e.retryAt = time.Now().Add(min(c.ttl, time.Minute))
				c.mu.Lock()
				c.items[key] = e
				c.mu.Unlock()
			}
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
	if !fetched {
		report(true)
	}
	return v.(V), nil
}
