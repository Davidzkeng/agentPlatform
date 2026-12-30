package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"agentplatform/internal/config"
	"agentplatform/internal/llm"
	"agentplatform/internal/server/api"
	"agentplatform/internal/server/core"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
	"agentplatform/internal/tools/plugins"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Printf("failed to load config: %v", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Printf("failed to open store: %v", err)
		os.Exit(1)
	}
	if err := st.Migrate(ctx); err != nil {
		log.Printf("failed to migrate database: %v", err)
		_ = st.Close()
		os.Exit(1)
	}
	if cfg.SeedDemo {
		if err := st.SeedDemo(ctx); err != nil {
			log.Printf("failed to seed demo data: %v", err)
			_ = st.Close()
			os.Exit(1)
		}
	}

	llmClient, err := llm.New(*cfg)
	if err != nil {
		log.Printf("failed to create llm client: %v", err)
		_ = st.Close()
		os.Exit(1)
	}
	registry := tools.NewRegistry()
	if err := plugins.RegisterAll(registry, llmClient); err != nil {
		log.Fatalf("failed to register tool plugins: %v", err)
	}
	hub := ws.NewHub()
	engine := core.NewMeetingEngine(st, llmClient, hub, cfg.MaxContextMessages, core.StoreTaskSink{}, registry)
	if err := engine.RecoverInterrupted(ctx); err != nil {
		log.Printf("failed to recover interrupted meetings: %v", err)
		_ = st.Close()
		os.Exit(1)
	}
	handler := api.NewRouter(api.Deps{
		Store:  st,
		Hub:    hub,
		LLM:    llmClient,
		Engine: engine,
		Tools:  registry,
	})

	srv := &http.Server{
		Addr:    ":" + cfg.Port,
		Handler: handler,
	}

	go func() {
		log.Printf("server listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("server error: %v", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down server...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
		_ = st.Close()
		os.Exit(1)
	}
	if err := st.Close(); err != nil {
		log.Printf("failed to close store: %v", err)
		os.Exit(1)
	}
	log.Printf("server stopped")
}
