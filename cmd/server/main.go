package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	if cfg.FIRMSKey != "" {
		log.Printf("fires source enabled (NASA FIRMS)")
	}
	if cfg.OpenAQKey != "" {
		log.Printf("station AQ source enabled (OpenAQ)")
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
