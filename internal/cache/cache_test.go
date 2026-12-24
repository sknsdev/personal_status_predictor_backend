package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSharedRefreshAndFailureBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := Named[int]("test_shared_refresh", time.Hour)
		ctx := t.Context()
		release := make(chan struct{})
		var calls atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				v, err := c.GetOrFetch(ctx, "cell", func(context.Context) (int, error) {
					calls.Add(1)
					<-release
					return 7, nil
				})
				if err != nil || v != 7 {
					t.Errorf("shared refresh: got (%d, %v)", v, err)
				}
			})
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("got %d upstream calls for one cell", got)
		}

		offline := errors.New("offline")
		for range 3 {
			_, err := c.GetOrFetch(ctx, "offline", func(context.Context) (int, error) {
				calls.Add(1)
				return 0, offline
			})
			if !errors.Is(err, offline) {
				t.Fatal(err)
			}
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("failed refresh was retried immediately: %d total calls", got)
		}
		time.Sleep(time.Minute)
		v, err := c.GetOrFetch(ctx, "offline", func(context.Context) (int, error) { return 9, nil })
		if err != nil || v != 9 {
			t.Fatalf("refresh after backoff: got (%d, %v)", v, err)
		}
	})
}
