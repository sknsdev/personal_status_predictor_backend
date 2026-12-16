package main

import (
	"context"
	"log"
	"net/http"
	_ "net/http/pprof" // /debug/pprof на отдельном порту (PSP_PPROF_ADDR)
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	// встраиваем базу таймзон IANA в бинарник: в alpine-контейнерах нет
	// /usr/share/zoneinfo, без этого LoadLocation("Europe/Moscow") молча
	// деградирует в UTC и сдвигает местные дни (rated_on, дайджесты).
	_ "time/tzdata"

	"psp/internal/api"
	"psp/internal/config"
	"psp/internal/source"
	"psp/internal/store"
)

func main() {
	cfg := config.Load()
	ctx := context.Background()

	st, err := store.Connect(ctx, cfg.DBURL)
	if err != nil {
		log.Fatalf("connect to postgres: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	log.Printf("postgres ok, migrations applied")

	agg := source.NewAggregator(cfg)
	// прогрев глобальных кэшей (геомагнитика, сейсмика) — не блокируем запуск
	go func() {
		warmCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		agg.WarmGlobal(warmCtx)
		log.Printf("global caches warmed (ipg, kp, usgs)")
	}()

	// фоновый снапшотинг условий всех пользователей
	snapCtx, snapCancel := context.WithCancel(context.Background())
	apiServer := api.New(st, agg, cfg)
	go apiServer.RunSnapshotter(snapCtx, cfg.SnapshotPoll)
	// утренние дайджесты: тикер проверяет местное время каждого пользователя
	go apiServer.RunDigest(snapCtx, cfg.DigestTick)
	// дневные rollup-агрегаты: снапшоты сворачиваются в day_conditions по
	// локальным дням; первый проход (backfill) идёт сразу при старте —
	// до первого retention-прохода сырых снапшотов
	go apiServer.RunDailyRollup(snapCtx, time.Hour)
	if cfg.FIRMSKey != "" {
		log.Printf("fires source enabled (NASA FIRMS)")
	}
	if cfg.OpenAQKey != "" {
		log.Printf("station AQ source enabled (OpenAQ)")
	}
	// OAuth-провайдеры: только имена включённых, без client_id/secret.
	if enabled := apiServer.OAuthEnabledProviders(); len(enabled) > 0 {
		log.Printf("oauth providers enabled: %s", strings.Join(enabled, ", "))
	} else {
		log.Printf("oauth providers: none enabled (email/password only)")
	}

	// pprof-эндпоинты на отдельном порту: включается только PSP_PPROF_ADDR
	if cfg.PprofAddr != "" {
		go func() {
			log.Printf("pprof listening on %s", cfg.PprofAddr)
			if err := http.ListenAndServe(cfg.PprofAddr, nil); err != nil {
				log.Printf("pprof server: %v", err)
			}
		}()
	}

	// retention: сырые снапшоты старше RetentionDays без оценки рядом — удаляются
	if cfg.RetentionDays > 0 {
		go func() {
			prune := func() {
				n, err := st.PruneObservations(snapCtx, cfg.RetentionDays)
				if err != nil {
					log.Printf("retention: %v", err)
					return
				}
				if n > 0 {
					log.Printf("retention: pruned %d stale observations", n)
				}
			}
			prune()
			t := time.NewTicker(24 * time.Hour)
			defer t.Stop()
			for {
				select {
				case <-snapCtx.Done():
					return
				case <-t.C:
					prune()
				}
			}
		}()
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiServer.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("listening on %s", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server: %v", err)
		}
	}()

	// graceful shutdown по Ctrl+C / SIGTERM
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Printf("shutting down...")
	snapCancel()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	log.Printf("bye")
}
