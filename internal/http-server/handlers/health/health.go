// Package health реализует два разных эндпоинта:
//
//	/health — liveness: процесс жив. Не ходит во внешние зависимости.
//	/ready  — readiness: можно ли принимать трафик (PostgreSQL + Redis).
//
// Смешивать их нельзя: если liveness начнёт зависеть от БД, то при недоступной
// БД менеджер процессов будет рестартовать живой сервис вместо того, чтобы
// просто вывести его из балансировки.
package health

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"

	resp "url-shortener/internal/lib/api/response"
	"url-shortener/internal/lib/logger/sl"
)

const checkTimeout = 2 * time.Second

// Pinger — общий контракт проверки зависимости (реализуется storage и cache).
type Pinger interface {
	Ping(ctx context.Context) error
}

// Liveness всегда отвечает 200, пока процесс способен обработать запрос.
func Liveness(log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "handlers.health.Liveness"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)
		log.Debug("liveness check")

		render.JSON(w, r, resp.OK())
	}
}

// Readiness проверяет PostgreSQL и Redis. Любая недоступная зависимость — 503.
func Readiness(log *slog.Logger, pg Pinger, cache Pinger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "handlers.health.Readiness"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
		defer cancel()

		var failed []string

		if err := pg.Ping(ctx); err != nil {
			log.Error("postgres is not ready", sl.Err(err))
			failed = append(failed, "postgres")
		}
		if err := cache.Ping(ctx); err != nil {
			log.Error("redis is not ready", sl.Err(err))
			failed = append(failed, "redis")
		}

		if len(failed) > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			render.JSON(w, r, resp.Error("not ready: "+strings.Join(failed, ", ")))

			return
		}

		render.JSON(w, r, resp.OK())
	}
}
