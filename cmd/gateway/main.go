// Command gateway is the MCP Gateway entry point.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/sunh3997-eng/mcp-gateway/internal/audit"
	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/billing"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
	"github.com/sunh3997-eng/mcp-gateway/internal/proxy"
	"github.com/sunh3997-eng/mcp-gateway/internal/ratelimit"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfgPath := "configs/gateway.yaml"
	if v := os.Getenv("GATEWAY_CONFIG"); v != "" {
		cfgPath = v
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		slog.Error("failed to load config", "path", cfgPath, "error", err)
		os.Exit(1)
	}

	// Ensure data directory exists for SQLite.
	if err := os.MkdirAll("data", 0o755); err != nil {
		slog.Error("failed to create data dir", "error", err)
		os.Exit(1)
	}

	auditLogger, err := audit.New(cfg.SQLite.Path)
	if err != nil {
		slog.Error("failed to init audit logger", "error", err)
		os.Exit(1)
	}
	defer auditLogger.Close()

	meter, err := billing.New(cfg.SQLite.Path)
	if err != nil {
		slog.Error("failed to init billing meter", "error", err)
		os.Exit(1)
	}
	defer meter.Close()

	limiter := ratelimit.New(cfg.Redis, cfg.RateLimit)
	authMW := auth.New(cfg.Auth)
	proxyHandler := proxy.New(cfg.Upstreams, auditLogger, meter)

	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Recoverer)
	r.Use(requestLogger(logger))

	// Health check – no auth required.
	r.Get("/health", healthHandler)

	// Stats – requires auth.
	r.With(authMW.Handler).Get("/api/stats", statsHandler(meter, auditLogger))

	// MCP proxy – requires auth + rate limiting.
	r.With(authMW.Handler, limiter.Handler).Handle("/mcp/*", proxyHandler)

	// Dashboard SPA – served from web/
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "web/dashboard.html")
	})

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:      r,
		ReadTimeout:  time.Duration(cfg.Server.ReadTimeout) * time.Second,
		WriteTimeout: time.Duration(cfg.Server.WriteTimeout) * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		slog.Info("gateway starting", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-quit
	slog.Info("shutdown signal received")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	slog.Info("gateway stopped")
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

func statsHandler(m *billing.Meter, al *audit.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		stats, err := m.GetStats()
		if err != nil {
			slog.Error("stats query failed", "error", err)
			http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
			return
		}

		recent, err := al.RecentCalls(50)
		if err != nil {
			slog.Error("recent calls query failed", "error", err)
			recent = []audit.RecentEntry{}
		}

		resp := map[string]interface{}{
			"total_calls":  stats.TotalCalls,
			"calls_today":  stats.CallsToday,
			"top_users":    stats.TopUsers,
			"recent_calls": recent,
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// requestLogger is a structured slog middleware.
func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ww := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)
			start := time.Now()
			next.ServeHTTP(ww, r)
			logger.Info("http",
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", chimiddleware.GetReqID(r.Context()),
			)
		})
	}
}
