package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"psp/internal/i18n"
	"psp/internal/metrics"
	"psp/internal/model"
)

// digest.go — утренние дайджесты в webhook.
//
// Пользователь включает notify (POST /users/{id}/notify): час и URL.
// Когда местный час >= заданного и за сегодня дайджест ещё не уходил,
// на webhook отправляется POST: индекс качества дня с локализованными
// подписями факторов + напоминание оценить вчерашний день.
// Ссылка на пользователя — только его собственный webhook URL.

func (s *Server) RunDigest(ctx context.Context, tick time.Duration) {
	if tick <= 0 {
		return
	}
	// первый проход сразу — не ждём первого тика
	s.digestPass(ctx)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.digestPass(ctx)
		}
	}
}

func (s *Server) digestPass(ctx context.Context) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		log.Printf("digest: list users: %v", err)
		return
	}
	for _, u := range users {
		if ctx.Err() != nil {
			return
		}
		if !u.LocationSet {
			continue // без координат индекс дня не построить
		}
		if u.NotifyHour == nil || u.WebhookURL == nil {
			continue
		}
		s.maybeDigest(ctx, u)
	}
}

func (s *Server) maybeDigest(ctx context.Context, u model.User) {
	loc := userLocation(u.Timezone)
	now := time.Now().In(loc)
	if now.Hour() < *u.NotifyHour {
		return // местное утро ещё не наступило
	}
	today := now.Format("2006-01-02")

	ready, err := s.store.DigestReady(ctx, u.ID, today)
	if err != nil {
		log.Printf("digest: state user %d: %v", u.ID, err)
		return
	}
	if !ready {
		return
	}

	conds := s.agg.Conditions(ctx, u.Latitude, u.Longitude)

	if conds.DayIndex == nil {
		return
	}
	type factor struct {
		ID    string  `json:"id"`
		Label string  `json:"label"`
		Delta float64 `json:"delta"`
	}
	factors := make([]factor, 0, len(conds.DayIndex.Factors))
	for _, f := range conds.DayIndex.Factors {
		factors = append(factors, factor{
			ID:    f.Name,
			Label: i18n.FactorLabel(u.Locale, f.Name),
			Delta: f.Delta,
		})
	}

	payload := map[string]any{
		"type":       "morning_digest",
		"user_id":    u.ID,
		"local_date": today,
		"language":   u.Locale,
		"day_index": map[string]any{
			"score":      conds.DayIndex.Score,
			"components": conds.DayIndex.Components,
			"band":       conds.DayIndex.Band,
			"coverage":   conds.DayIndex.Coverage,
			"factors":    factors,
		},
		"prompt": i18n.Message(u.Locale, "digest_prompt"),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}

	claimed, err := s.store.ClaimDigest(ctx, u, today)
	if err != nil {
		log.Printf("digest: claim user %d: %v", u.ID, err)
		return
	}
	if !claimed || time.Now().In(loc).Format("2006-01-02") != today {
		return
	}
	if !validWebhookURL(*u.WebhookURL) {
		metrics.ObserveDigest("invalid_url")
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, *u.WebhookURL, bytes.NewReader(body))
	if err != nil {
		metrics.ObserveDigest("invalid_url")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("psp-digest-%d-%s", u.ID, today))
	// The persisted retry schedule owns POST retries, including connection failures.
	req.GetBody = nil

	resp, err := webhookClient.Do(req)
	if err != nil {
		metrics.ObserveDigest("error")
		log.Printf("digest: user %d webhook request failed: %v", u.ID, webhookCause(err))
		return
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		metrics.ObserveDigest("bad_status")
		log.Printf("digest: user %d webhook status %d", u.ID, resp.StatusCode)
		return
	}

	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.store.MarkDigest(markCtx, u.ID, today); err != nil {
		metrics.ObserveDigest("mark_error")
		log.Printf("digest: mark user %d: %v", u.ID, err)
		return
	}
	metrics.ObserveDigest("ok")
	log.Printf("digest: user %d (%s) sent for %s", u.ID, u.Name, today)
}
