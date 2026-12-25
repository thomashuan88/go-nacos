package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	configclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"

	"user-api/internal/config"
	"user-api/internal/httpapi"
	"user-api/internal/metrics"
	"user-api/internal/nacos"
	"user-api/internal/store"
	"user-api/internal/version"
)

func main() {
	os.Exit(run())
}

func run() int {
	boot := config.LoadBootstrap()
	log := newLogger(boot.LogLevel)
	log.Info("starting user-api",
		"version", version.Version,
		"nacos_server", boot.NacosServer,
		"nacos_namespace", boot.NacosNamespace,
		"nacos_group", boot.NacosGroup,
		"nacos_data_id", boot.NacosDataID,
	)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Connect to Nacos (bootstrap settings from env).
	configClient, namingClient, err := nacos.NewClients(boot)
	if err != nil {
		log.Error("failed to create nacos clients", "err", err)
		return 1
	}
	defer configClient.CloseClient()
	defer namingClient.CloseClient()

	// 2. Pull application config from Nacos. Retry briefly in case Nacos is
	// still warming up when the pod starts.
	raw, err := fetchConfigWithRetry(rootCtx, configClient, boot, log)
	if err != nil {
		log.Error("failed to load config from nacos", "err", err)
		return 1
	}
	cfg, err := config.Parse(raw, boot.Port)
	if err != nil {
		log.Error("invalid config from nacos", "err", err)
		return 1
	}
	cfgMgr := config.NewManager(cfg)
	log.Info("config loaded from nacos",
		"http_port", cfg.Server.Port,
		"db_host", cfg.Database.Host,
		"db_port", cfg.Database.Port,
		"db_name", cfg.Database.Name,
		"db_max_conns", cfg.Database.MaxConns,
		"read_only", cfg.Features.ReadOnly,
	)

	// 3. Subscribe to config changes. Only features are hot-reloadable; the
	// listener logs when non-reloadable settings change and need a restart.
	if err := nacos.ListenConfig(configClient, boot, func(content string) {
		newCfg, err := config.Parse(content, boot.Port)
		if err != nil {
			log.Error("ignoring invalid config update from nacos", "err", err)
			return
		}
		prev := cfgMgr.Current()
		cfgMgr.Set(newCfg)
		log.Info("config refreshed from nacos", "read_only", newCfg.Features.ReadOnly)
		if newCfg.Database != prev.Database {
			log.Warn("database settings changed in nacos; restart pods to apply them")
		}
		if newCfg.Server != prev.Server {
			log.Warn("server settings changed in nacos; restart pods to apply them")
		}
	}); err != nil {
		log.Warn("failed to subscribe to nacos config changes", "err", err)
	}

	// 4. Connect to PostgreSQL using the config fetched from Nacos.
	pool, err := connectDB(rootCtx, cfg.Database, log)
	if err != nil {
		log.Error("failed to connect to database", "err", err)
		return 1
	}
	defer pool.Close()
	log.Info("connected to database", "host", cfg.Database.Host, "port", cfg.Database.Port, "database", cfg.Database.Name)

	metrics.BuildInfo.WithLabelValues(version.Version).Set(1)
	metrics.RegisterDBPoolStats(pool)

	userStore := store.New(pool)

	// 5. Keep user_api_users_total in sync with the database.
	go refreshUsersTotal(rootCtx, userStore, log)

	// 6. Register this pod in Nacos service discovery (naming).
	if boot.PodIP != "" {
		port := uint64(cfg.Server.Port)
		var regErr error
		for attempt := 1; attempt <= 5; attempt++ {
			if regErr = nacos.RegisterInstance(namingClient, boot, port); regErr == nil {
				break
			}
			log.Warn("nacos service registration failed; retrying", "attempt", attempt, "err", regErr)
			select {
			case <-rootCtx.Done():
			case <-time.After(2 * time.Second):
			}
		}
		if regErr != nil {
			log.Error("could not register instance in nacos; continuing without discovery", "err", regErr)
		} else {
			log.Info("registered instance in nacos", "service", boot.ServiceName, "group", boot.ServiceGroup, "ip", boot.PodIP, "port", port)
		}
	} else {
		log.Warn("POD_IP is not set; skipping nacos service registration")
	}

	// 7. Start the HTTP server.
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:           httpapi.New(cfgMgr, userStore, pool, log).Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       time.Duration(cfg.Server.ReadTimeoutSeconds) * time.Second,
		WriteTimeout:      time.Duration(cfg.Server.WriteTimeoutSeconds) * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", srv.Addr)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case <-rootCtx.Done():
		log.Info("shutdown signal received")
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			return 1
		}
	}

	// 8. Graceful shutdown: drain HTTP, then deregister from Nacos.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful http shutdown failed", "err", err)
	}

	if boot.PodIP != "" {
		deregCtx, deregCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer deregCancel()
		done := make(chan error, 1)
		go func() { done <- nacos.DeregisterInstance(namingClient, boot, uint64(cfg.Server.Port)) }()
		select {
		case err := <-done:
			if err != nil {
				log.Warn("failed to deregister instance from nacos", "err", err)
			} else {
				log.Info("deregistered instance from nacos")
			}
		case <-deregCtx.Done():
			log.Warn("timed out deregistering instance from nacos")
		}
	}

	log.Info("user-api stopped")
	return 0
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}

func fetchConfigWithRetry(ctx context.Context, cc configclient.IConfigClient, boot config.Bootstrap, log *slog.Logger) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= 10; attempt++ {
		raw, err := nacos.FetchConfig(cc, boot)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		log.Warn("nacos config not available yet; retrying", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return "", fmt.Errorf("config unavailable after retries: %w", lastErr)
}

func connectDB(ctx context.Context, d config.DatabaseConfig, log *slog.Logger) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(d.DSN())
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}
	poolCfg.MaxConns = d.MaxConns
	poolCfg.MaxConnLifetime = 30 * time.Minute
	poolCfg.MaxConnIdleTime = 5 * time.Minute
	poolCfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	var lastErr error
	for attempt := 1; attempt <= 15; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		lastErr = pool.Ping(pingCtx)
		cancel()
		if lastErr == nil {
			return pool, nil
		}
		log.Warn("database not ready yet; retrying", "attempt", attempt, "err", lastErr)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	pool.Close()
	return nil, fmt.Errorf("database unreachable after retries: %w", lastErr)
}

func refreshUsersTotal(ctx context.Context, st *store.UserStore, log *slog.Logger) {
	update := func() {
		qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		n, err := st.Count(qctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Warn("failed to refresh users_total metric", "err", err)
			}
			return
		}
		metrics.UsersTotal.Set(float64(n))
	}
	update()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
}
