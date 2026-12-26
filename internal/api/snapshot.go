package api

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"psp/internal/metrics"
	"psp/internal/model"
)

// RunSnapshotter — фоновый снапшотинг условий всех пользователей.
// Каждые poll запускает проход: для каждого пользователя, чей последний
// снапшот старше SnapshotInterval, собирает условия и пишет в историю.
// Снапшоты не зависят от того, заходит ли пользователь в API: временной
// ряд условий становится равномерным — это важно для обучающих пар.
func (s *Server) RunSnapshotter(ctx context.Context, poll time.Duration) {
	if poll <= 0 {
		return
	}
	// первый проход сразу при старте — не ждём первого тика
	s.snapshotPass(ctx)
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.snapshotPass(ctx)
		}
	}
}

// snapshotPass — один проход по всем пользователям.
// Сбор идёт пулом из SnapshotWorkers горутин: тысяча пользователей
// не превращается в тысячу одновременных запросов к источникам,
// но и не обрабатывается строго по одному. Сетка кэша агрегатора
// дедуплицирует соседние точки: толпа в одном городе = один fetch.
// Возвращает число записанных снапшотов (для админ-маршрута).
func (s *Server) snapshotPass(ctx context.Context) int64 {
	start := time.Now()
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		log.Printf("snapshotter: list users: %v", err)
		return 0
	}
	if len(users) == 0 {
		metrics.SnapshotPass.Set(time.Since(start).Seconds())
		metrics.SnapshotUsers.Set(0)
		return 0
	}

	workers := s.cfg.SnapshotWorkers
	if workers > len(users) {
		workers = len(users)
	}
	if workers < 1 {
		workers = 1
	}

	var (
		jobs    = make(chan model.User)
		wg      sync.WaitGroup
		written int64
		mu      sync.Mutex
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range jobs {
				if ctx.Err() != nil {
					return
				}
				if s.snapshotUser(ctx, u) {
					mu.Lock()
					written++
					mu.Unlock()
				}
			}
		}()
	}
	for _, u := range users {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			metrics.SnapshotPass.Set(time.Since(start).Seconds())
			metrics.SnapshotUsers.Set(float64(written))
			return written
		case jobs <- u:
		}
	}
	close(jobs)
	wg.Wait()

	metrics.SnapshotPass.Set(time.Since(start).Seconds())
	metrics.SnapshotUsers.Set(float64(written))
	return written
}

// snapshotUser — сбор и запись снапшота одного пользователя.
// Возвращает true, если снапшот был записан (для метрик прохода).
func (s *Server) snapshotUser(ctx context.Context, u model.User) bool {
	if !u.LocationSet {
		return false // без координат снапшот невозможен (пользователь без локации)
	}
	last, err := s.store.LastObservationAt(ctx, u.ID)
	if err != nil {
		log.Printf("snapshotter: last obs user %d: %v", u.ID, err)
		return false
	}
	if !last.IsZero() && time.Since(last) < s.cfg.SnapshotInterval {
		return false // свежий снапшот уже есть
	}
	conds := s.agg.Conditions(ctx, u.Latitude, u.Longitude)
	s.attachPersonal(ctx, &u, conds)
	payload, err := json.Marshal(conds)
	if err != nil {
		return false
	}
	inserted, err := s.store.InsertObservationIfDue(ctx, u.ID, u.Latitude, u.Longitude, payload, s.cfg.SnapshotInterval)
	if err != nil {
		logSnapshotErr(u.ID, err)
		return false
	}
	if inserted {
		log.Printf("snapshotter: user %d (%s) snapshotted", u.ID, u.Name)
	}
	return inserted
}

func logSnapshotErr(userID int64, err error) {
	log.Printf("snapshot insert for user %d failed: %v", userID, err)
}
