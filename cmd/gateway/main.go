package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yogel/db-access-gateway/internal/api"
	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/config"
	"github.com/yogel/db-access-gateway/internal/control"
	queryservice "github.com/yogel/db-access-gateway/internal/query"
	"github.com/yogel/db-access-gateway/internal/target"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration invalid: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	store, err := control.Open(cfg.ControlDSN, cfg.TokenPepper)
	if err != nil {
		return fmt.Errorf("open control store: %w", err)
	}
	defer func() { _ = store.Close() }()
	if err := prepareControlStore(ctx, store); err != nil {
		return err
	}
	registry := target.NewRegistry(cfg.TargetLocation)
	defer func() { _ = registry.Close() }()

	server := &http.Server{Addr: cfg.HTTPAddr, Handler: securityHeaders(newMux(cfg, store, registry)),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	slog.Info("gateway started", "addr", cfg.HTTPAddr)
	select {
	case err := <-serveErr:
		return fmt.Errorf("server failed: %w", err)
	case <-ctx.Done():
	}
	// Drain in-flight requests before the deferred pools close.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

func prepareControlStore(ctx context.Context, store *control.Store) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := waitForControlStore(ctx, store); err != nil {
		return fmt.Errorf("control store unavailable: %w", err)
	}
	if err := store.Migrate(ctx); err != nil {
		return fmt.Errorf("control migration failed: %w", err)
	}
	hash, err := auth.HashPassword("admin_123")
	if err != nil {
		return fmt.Errorf("hash default admin password: %w", err)
	}
	if err := store.EnsureDefaultAdmin(ctx, hash); err != nil {
		return fmt.Errorf("create default admin: %w", err)
	}
	return nil
}

func newMux(cfg config.Config, store *control.Store, registry *target.Registry) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := store.Ping(ctx); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready"))
	})
	webAuth := api.NewWebAuth(store, cfg.TokenPepper)
	webAuth.Register(mux)
	api.NewAdminHandler(store, registry, cfg.AdminToken, webAuth).Register(mux)
	api.NewUserHandler(store, webAuth, cfg.TokenPepper).Register(mux)
	mcpHandler := api.NewMCPHandler(store, queryservice.NewService(store, registry), cfg.TokenPepper)
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/mcp/", mcpHandler)
	mux.Handle("/", spaHandler(cfg.WebDir))
	return mux
}

func waitForControlStore(ctx context.Context, store *control.Store) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := store.Ping(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'")
		next.ServeHTTP(w, r)
	})
}

func spaHandler(root string) http.Handler {
	absolute, _ := filepath.Abs(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		path := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if path == "." {
			path = "index.html"
		}
		candidate := filepath.Join(absolute, path)
		if !strings.HasPrefix(candidate, absolute+string(os.PathSeparator)) && candidate != absolute {
			http.NotFound(w, r)
			return
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			if path == "index.html" {
				w.Header().Set("Cache-Control", "no-store")
			}
			http.ServeFile(w, r, candidate)
			return
		}
		index := filepath.Join(absolute, "index.html")
		if _, err := os.Stat(index); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, index)
	})
}
