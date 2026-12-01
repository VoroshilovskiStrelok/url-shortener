package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"url-shortener/internal/config"
)

// На сервере .env может отсутствовать: переменные приходят из systemd (EnvironmentFile).
func TestLoadWithoutEnvFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "postgres://user:pass@127.0.0.1:5432/db")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, "postgres://user:pass@127.0.0.1:5432/db", cfg.DatabaseURL)
	require.Equal(t, "127.0.0.1:8000", cfg.HTTPAddr, "значение по умолчанию из тега env-default")
	require.Equal(t, "info", cfg.LogLevel)
	require.Equal(t, "urlshortener", cfg.RedisUser, "ACL-пользователь по умолчанию")
	require.Equal(t, "127.0.0.1:6379", cfg.RedisAddr)
}

// Регрессия: нечитаемый .env в рабочем каталоге не должен ронять приложение.
// Именно на этом упал первый запуск на стенде: .env принадлежит appsvc и недоступен
// тому пользователю, от имени которого случайно запустили бинарник.
func TestLoadWithUnreadableEnvFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("под root права 000 не ограничивают доступ")
	}

	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	require.NoError(t, os.WriteFile(envPath, []byte("DATABASE_URL=postgres://from-file\n"), 0o600))
	require.NoError(t, os.Chmod(envPath, 0o000))
	t.Cleanup(func() { _ = os.Chmod(envPath, 0o600) })

	t.Chdir(dir)
	t.Setenv("DATABASE_URL", "postgres://from-env")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, "postgres://from-env", cfg.DatabaseURL, "значение должно прийти из окружения")
}

// Локальный запуск: при пустом окружении значения подхватываются из .env.
func TestLoadWithEnvFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"),
		[]byte("DATABASE_URL=postgres://from-file\n"), 0o600))
	t.Chdir(dir)

	t.Setenv("DATABASE_URL", "placeholder")
	require.NoError(t, os.Unsetenv("DATABASE_URL"))

	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, "postgres://from-file", cfg.DatabaseURL)
}
