package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"url-shortener/internal/cache"
	"url-shortener/internal/config"
	"url-shortener/internal/http-server/handlers/health"
	"url-shortener/internal/http-server/handlers/redirect"
	"url-shortener/internal/http-server/handlers/remove"
	"url-shortener/internal/http-server/handlers/root"
	"url-shortener/internal/http-server/handlers/url/save"
	"url-shortener/internal/lib/logger/handlers/slogpretty"
	"url-shortener/internal/lib/logger/sl"
	"url-shortener/internal/service"
	"url-shortener/internal/storage/postgres"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const (
	envLocal = "local"
	envDev   = "dev"
	envProd  = "prod"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", sl.Err(err))
		os.Exit(1)
	}
}

// run содержит всю логику: main остаётся тонким, а ошибки возвращаются наверх.
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := setupLogger(cfg)

	log.Info("starting url-shortener",
		slog.String("env", cfg.Env),
		slog.String("addr", cfg.HTTPAddr),
		// uid в логе: сразу видно, под каким пользователем поднялся процесс
		slog.Int("uid", os.Getuid()),
	)

	// Контекст, который отменяется по SIGINT/SIGTERM — сигнал к graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- PostgreSQL ---
	db, err := postgres.New(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer db.Close()
	log.Info("postgres connected")

	// --- Redis (кэш) ---
	redisCache := cache.New(cfg.RedisAddr, cfg.RedisUser, cfg.RedisPassword, cfg.RedisDB, cfg.CacheTTL, log)
	defer func() {
		if err := redisCache.Close(); err != nil {
			log.Warn("failed to close redis client", sl.Err(err))
		}
	}()

	// Проверять Redis на старте не обязательно: cache-aside деградирует до PostgreSQL.
	if err := redisCache.Ping(ctx); err != nil {
		log.Warn("redis is not available, running without cache", sl.Err(err))
	} else {
		log.Info("redis connected",
			slog.String("user", cfg.RedisUser),
			slog.String("cache_ttl", cfg.CacheTTL.String()),
		)
	}

	urlService := service.New(db, redisCache, log)

	router := chi.NewRouter()

	router.Use(middleware.RequestID)
	router.Use(middleware.RealIP)
	router.Use(middleware.Logger)
	router.Use(middleware.Recoverer)
	router.Use(middleware.URLFormat)

	// --- Служебные эндпоинты (без аутентификации) ---
	router.Get("/health", health.Liveness(log))
	router.Get("/ready", health.Readiness(log, db, redisCache))

	// BasicAuth только на изменяющих запросах. Чтение и редирект — публичные.
	auth := func(next http.Handler) http.Handler { return next }
	if cfg.AuthEnabled() {
		auth = middleware.BasicAuth("url-shortener", map[string]string{
			cfg.HTTPUser: cfg.HTTPPassword,
		})
	}

	router.Group(func(r chi.Router) {
		r.Use(auth)

		r.Post("/", save.New(log, urlService))
		r.Delete("/{alias}", remove.New(log, urlService))

		// Совместимость с путями из туториала.
		r.Post("/url", save.New(log, urlService))
		r.Delete("/url/{alias}", remove.New(log, urlService))
	})

	router.Get("/{alias}", redirect.New(log, urlService))

	// GET / — точка входа для браузера: статику отдаёт Nginx, приложение только
	// перенаправляет. POST / по-прежнему создаёт ссылку (маршрут зарегистрирован выше).
	router.Get("/", root.New())

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      router,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		IdleTimeout:  cfg.IdleTimeout,
	}

	// Сервер работает в отдельной горутине, чтобы main мог ждать сигнал.
	serverErr := make(chan error, 1)
	go func() {
		log.Info("http server started", slog.String("addr", cfg.HTTPAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received")
	}

	// --- Graceful shutdown ---
	// Новые соединения не принимаются, текущие запросы доигрываются,
	// затем закрываются пул PG и клиент Redis (defer выше).
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}

	log.Info("server stopped gracefully")

	return nil
}

func setupLogger(cfg *config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.SlogLevel()}

	switch cfg.Env {
	case envLocal:
		return slog.New(slogpretty.PrettyHandlerOptions{
			SlogOpts: opts,
		}.NewPrettyHandler(os.Stdout))
	case envDev, envProd:
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	default:
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
}
