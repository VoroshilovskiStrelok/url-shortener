package cache

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"url-shortener/internal/lib/logger/sl"
)

// keyPrefix — пространство ключей приложения. ACL-пользователь Redis ограничен
// шаблоном ~cache:*, поэтому приложение физически не может читать чужие ключи.
const keyPrefix = "cache:"

const opTimeout = 2 * time.Second

// Cache — обёртка над Redis для cache-aside.
//
// Ключевое свойство: кэш не является точкой отказа. Любая ошибка Redis трактуется
// как промах кэша, запрос уходит в PostgreSQL, а ошибка попадает в лог.
type Cache struct {
	rdb *redis.Client
	ttl time.Duration
	log *slog.Logger
}

func New(addr, username, password string, db int, ttl time.Duration, log *slog.Logger) *Cache {
	rdb := redis.NewClient(&redis.Options{
		Addr: addr,
		// Username обязателен при работе через ACL: только пара username+password
		// превращается в AUTH <user> <pass>. Без него go-redis логинится как default.
		Username:     username,
		Password:     password,
		DB:           db,
		DialTimeout:  opTimeout,
		ReadTimeout:  opTimeout,
		WriteTimeout: opTimeout,
	})

	return &Cache{rdb: rdb, ttl: ttl, log: log}
}

// Get возвращает значение и признак попадания в кэш.
func (c *Cache) Get(ctx context.Context, alias string) (string, bool) {
	val, err := c.rdb.Get(ctx, keyPrefix+alias).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			c.log.Warn("cache get failed, falling back to postgres", sl.Err(err))
		}
		return "", false
	}

	return val, true
}

// Set кладёт значение в кэш с TTL. Ошибка не возвращается: недоступность кэша
// не должна ломать успешно выполненный запрос.
func (c *Cache) Set(ctx context.Context, alias, url string) {
	if err := c.rdb.Set(ctx, keyPrefix+alias, url, c.ttl).Err(); err != nil {
		c.log.Warn("cache set failed", sl.Err(err))
	}
}

// Delete инвалидирует ключ. Вызывается на POST и DELETE.
func (c *Cache) Delete(ctx context.Context, alias string) {
	if err := c.rdb.Del(ctx, keyPrefix+alias).Err(); err != nil {
		c.log.Warn("cache delete failed", sl.Err(err))
	}
}

// Ping проверяет доступность Redis — используется эндпоинтом /ready.
func (c *Cache) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

// Close закрывает соединения с Redis (graceful shutdown).
func (c *Cache) Close() error {
	return c.rdb.Close()
}
