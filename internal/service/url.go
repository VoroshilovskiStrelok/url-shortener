// Package service связывает хранилище и кэш и реализует схему cache-aside.
//
// Обработчики получают именно сервис, поэтому работа с кэшем не размазана по
// HTTP-слою: инвалидация выполняется в одном месте.
package service

import (
	"context"
	"log/slog"
	"time"
)

// opTimeout ограничивает время операции с внешним ресурсом. Обработчики не
// передают сюда request-context, поэтому таймаут задаётся здесь: зависшая БД
// не должна держать HTTP-запрос бесконечно.
const opTimeout = 3 * time.Second

// Storage — часть контракта хранилища, нужная сервису.
type Storage interface {
	SaveURL(ctx context.Context, urlToSave, alias string) (int64, error)
	GetURL(ctx context.Context, alias string) (string, error)
	DeleteURL(ctx context.Context, alias string) error
}

// Cache — часть контракта кэша, нужная сервису.
type Cache interface {
	Get(ctx context.Context, alias string) (string, bool)
	Set(ctx context.Context, alias, url string)
	Delete(ctx context.Context, alias string)
}

type URL struct {
	storage Storage
	cache   Cache
	log     *slog.Logger
}

func New(storage Storage, cache Cache, log *slog.Logger) *URL {
	return &URL{storage: storage, cache: cache, log: log}
}

// SaveURL создаёт ссылку. После успешной записи ключ кэша инвалидируется:
// запись могла существовать от предыдущего значения alias.
func (s *URL) SaveURL(urlToSave, alias string) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	id, err := s.storage.SaveURL(ctx, urlToSave, alias)
	if err != nil {
		return 0, err
	}

	s.cache.Delete(ctx, alias)

	return id, nil
}

// GetURL — cache-aside: Redis → промах → PostgreSQL → SETEX.
func (s *URL) GetURL(alias string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	if url, ok := s.cache.Get(ctx, alias); ok {
		return url, nil
	}

	url, err := s.storage.GetURL(ctx, alias)
	if err != nil {
		return "", err
	}

	s.cache.Set(ctx, alias, url)

	return url, nil
}

// DeleteURL удаляет ссылку и обязательно инвалидирует кэш — независимо от исхода,
// иначе после удаления возможен редирект из устаревшего ключа.
func (s *URL) DeleteURL(alias string) error {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	err := s.storage.DeleteURL(ctx, alias)

	s.cache.Delete(ctx, alias)

	return err
}
