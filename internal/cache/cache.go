package cache

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// TTL — generic TTL-кэш с singleflight: параллельные запросы с одним ключом
// порождают ровно один поход к источнику, остальные ждут и переиспользуют результат.
type TTL[V any] struct {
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

func (c *TTL[V]) GetOrFetch(ctx context.Context, key string, fetch func(context.Context) (V, error)) (V, error) {
	var zero V

	// быстрый путь без блокировки на запись
	c.mu.RLock()
	if e, ok := c.items[key]; ok && time.Now().Before(e.exp) {
		c.mu.RUnlock()
		return e.val, nil
	}
	c.mu.RUnlock()

	v, err, _ := c.sf.Do(key, func() (any, error) {
		// double-check: пока мы ждали flight, другой горутин мог уже записать значение
		c.mu.RLock()
		if e, ok := c.items[key]; ok && time.Now().Before(e.exp) {
			c.mu.RUnlock()
			return e.val, nil
		}
		c.mu.RUnlock()

		val, err := fetch(ctx)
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
