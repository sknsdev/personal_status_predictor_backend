package api

import (
	"context"
	"encoding/json"
	"log"
	"time"
)

// RunSnapshotter — фоновый снапшотинг условий всех пользователей.
// Каждые poll запускает проход: для каждого пользователя, чей последний
// снапшот старше SnapshotInterval, собирает условия и пишет в историю.
// Снапшоты больше не зависят от того, заходит ли пользователь в API:
// временной ряд условий становится равномерным — это важно для
// обучающих пар «условия ↔ самочувствие».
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
func (s *Server) snapshotPass(ctx context.Context) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		log.Printf("snapshotter: list users: %v", err)
		return
	}
	for _, u := range users {
		if ctx.Err() != nil {
			return
		}
		last, err := s.store.LastObservationAt(ctx, u.ID)
		if err != nil {
			log.Printf("snapshotter: last obs user %d: %v", u.ID, err)
			continue
		}
		if !last.IsZero() && time.Since(last) < s.cfg.SnapshotInterval {
			continue // свежий снапшот уже есть
		}
		conds := s.agg.Conditions(ctx, u.Latitude, u.Longitude)
		payload, err := json.Marshal(conds)
		if err != nil {
			continue
		}
		if err := s.store.InsertObservation(ctx, u.ID, u.Latitude, u.Longitude, payload); err != nil {
			log.Printf("snapshotter: insert user %d: %v", u.ID, err)
			continue
		}
		log.Printf("snapshotter: user %d (%s) snapshotted", u.ID, u.Name)
	}
}
