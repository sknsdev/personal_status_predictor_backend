package api

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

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
func (s *Server) snapshotPass(ctx context.Context) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		log.Printf("snapshotter: list users: %v", err)
		return
	}
	if len(users) == 0 {
		return
	}

	workers := s.cfg.SnapshotWorkers
	if workers > len(users) {
		workers = len(users)
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan model.User)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range jobs {
				if ctx.Err() != nil {
					return
				}
				s.snapshotUser(ctx, u)
			}
		}()
	}
	for _, u := range users {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		case jobs <- u:
		}
	}
	close(jobs)
	wg.Wait()
}

// snapshotUser — сбор и запись снапшота одного пользователя.
func (s *Server) snapshotUser(ctx context.Context, u model.User) {
	last, err := s.store.LastObservationAt(ctx, u.ID)
	if err != nil {
		log.Printf("snapshotter: last obs user %d: %v", u.ID, err)
		return
	}
	if !last.IsZero() && time.Since(last) < s.cfg.SnapshotInterval {
		return // свежий снапшот уже есть
	}
	conds := s.agg.Conditions(ctx, u.Latitude, u.Longitude)
	payload, err := json.Marshal(conds)
	if err != nil {
		return
	}
	if err := s.store.InsertObservation(ctx, u.ID, u.Latitude, u.Longitude, payload); err != nil {
		logSnapshotErr(u.ID, err)
		return
	}
	log.Printf("snapshotter: user %d (%s) snapshotted", u.ID, u.Name)
}

func logSnapshotErr(userID int64, err error) {
	log.Printf("snapshot insert for user %d failed: %v", userID, err)
}
