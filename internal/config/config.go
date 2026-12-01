package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
	"github.com/joho/godotenv"
)

// Config — вся конфигурация приложения.
//
// Источник значений — переменные окружения. На сервере их подставляет systemd
// (EnvironmentFile=/opt/petproject/.env), при локальном запуске файл .env читается
// из рабочего каталога. Секретов в коде и в yaml-файлах внутри репозитория нет.
type Config struct {
	Env string `env:"ENV" env-default:"local"`

	// --- PostgreSQL ---
	DatabaseURL string `env:"DATABASE_URL" env-required:"true"`
	DBMaxConns  int32  `env:"DB_MAX_CONNS" env-default:"8"`

	// --- Redis ---
	RedisAddr     string `env:"REDIS_ADDR" env-default:"127.0.0.1:6379"`
	// RedisUser — имя ACL-пользователя. Дефолт "urlshortener" не случаен: без имени
	// go-redis отправляет AUTH <password> и аутентифицируется как пользователь default,
	// который на стенде выключен (WRONGPASS).
	RedisUser     string `env:"REDIS_USER" env-default:"urlshortener"`
	RedisPassword string `env:"REDIS_PASSWORD"`
	RedisDB       int    `env:"REDIS_DB" env-default:"0"`

	// --- HTTP ---
	HTTPAddr        string        `env:"HTTP_ADDR" env-default:"127.0.0.1:8000"`
	ReadTimeout     time.Duration `env:"HTTP_READ_TIMEOUT" env-default:"5s"`
	WriteTimeout    time.Duration `env:"HTTP_WRITE_TIMEOUT" env-default:"10s"`
	IdleTimeout     time.Duration `env:"HTTP_IDLE_TIMEOUT" env-default:"60s"`
	ShutdownTimeout time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" env-default:"15s"`

	// BasicAuth для изменяющих запросов (POST/DELETE).
	// Если HTTPUser пуст — аутентификация выключена (локальная отладка).
	HTTPUser     string `env:"HTTP_USER"`
	HTTPPassword string `env:"HTTP_PASSWORD"`

	// --- Кэш и логи ---
	CacheTTL time.Duration `env:"CACHE_TTL" env-default:"300s"`
	LogLevel string        `env:"LOG_LEVEL" env-default:"info"`
}

// Load читает .env (если есть) и переменные окружения.
func Load() (*Config, error) {
	// .env — удобство для локального запуска. На сервере переменные приходят из systemd
	// (EnvironmentFile), поэтому ни отсутствие файла, ни отсутствие прав на него ошибкой
	// не являются: конфигурация всё равно читается из окружения. Фатальной остаётся
	// только реальная ошибка разбора файла.
	if err := godotenv.Load(); err != nil &&
		!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("load .env: %w", err)
	}

	var cfg Config
	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return nil, fmt.Errorf("read env config: %w", err)
	}

	return &cfg, nil
}

// SlogLevel переводит строковый уровень логирования в slog.Level.
func (c *Config) SlogLevel() slog.Level {
	switch strings.ToLower(c.LogLevel) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// AuthEnabled сообщает, надо ли включать BasicAuth на изменяющих эндпоинтах.
func (c *Config) AuthEnabled() bool {
	return c.HTTPUser != ""
}
