package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"url-shortener/internal/lib/logger/handlers/slogdiscard"
	"url-shortener/internal/service"
	"url-shortener/internal/storage"
)

// fakeStorage и fakeCache позволяют проверить логику cache-aside без реальных
// PostgreSQL и Redis — то, что нельзя проверить, пока стенд не поднят.
type fakeStorage struct {
	url string
	err error

	getCalls    int
	saveCalls   int
	deleteCalls int
}

func (f *fakeStorage) SaveURL(_ context.Context, _, _ string) (int64, error) {
	f.saveCalls++

	return 1, f.err
}

func (f *fakeStorage) GetURL(_ context.Context, _ string) (string, error) {
	f.getCalls++
	if f.err != nil {
		return "", f.err
	}

	return f.url, nil
}

func (f *fakeStorage) DeleteURL(_ context.Context, _ string) error {
	f.deleteCalls++

	return f.err
}

type fakeCache struct {
	value string
	hit   bool

	setCalls    int
	deleteCalls int
}

func (f *fakeCache) Get(_ context.Context, _ string) (string, bool) {
	return f.value, f.hit
}

func (f *fakeCache) Set(_ context.Context, _, url string) {
	f.setCalls++
	f.value = url
	f.hit = true
}

func (f *fakeCache) Delete(_ context.Context, _ string) {
	f.deleteCalls++
	f.hit = false
}

func TestGetURLCacheHit(t *testing.T) {
	st := &fakeStorage{url: "https://from-db"}
	ca := &fakeCache{value: "https://from-cache", hit: true}

	svc := service.New(st, ca, slogdiscard.NewDiscardLogger())

	got, err := svc.GetURL("alias")
	require.NoError(t, err)
	assert.Equal(t, "https://from-cache", got)
	assert.Zero(t, st.getCalls, "при попадании в кэш PostgreSQL не должен опрашиваться")
}

func TestGetURLCacheMiss(t *testing.T) {
	st := &fakeStorage{url: "https://from-db"}
	ca := &fakeCache{hit: false}

	svc := service.New(st, ca, slogdiscard.NewDiscardLogger())

	got, err := svc.GetURL("alias")
	require.NoError(t, err)
	assert.Equal(t, "https://from-db", got)
	assert.Equal(t, 1, st.getCalls)
	assert.Equal(t, 1, ca.setCalls, "промах должен заполнять кэш (SETEX)")
}

func TestGetURLNotFoundIsNotCached(t *testing.T) {
	st := &fakeStorage{err: storage.ErrURLNotFound}
	ca := &fakeCache{hit: false}

	svc := service.New(st, ca, slogdiscard.NewDiscardLogger())

	_, err := svc.GetURL("alias")
	require.Error(t, err)
	assert.True(t, errors.Is(err, storage.ErrURLNotFound))
	assert.Zero(t, ca.setCalls, "отрицательный результат кэшировать нельзя")
}

func TestSaveURLInvalidatesCache(t *testing.T) {
	st := &fakeStorage{}
	ca := &fakeCache{value: "https://stale", hit: true}

	svc := service.New(st, ca, slogdiscard.NewDiscardLogger())

	_, err := svc.SaveURL("https://new", "alias")
	require.NoError(t, err)
	assert.Equal(t, 1, st.saveCalls)
	assert.Equal(t, 1, ca.deleteCalls, "запись должна инвалидировать ключ alias")
}

func TestDeleteURLInvalidatesCacheEvenOnError(t *testing.T) {
	st := &fakeStorage{err: storage.ErrURLNotFound}
	ca := &fakeCache{value: "https://stale", hit: true}

	svc := service.New(st, ca, slogdiscard.NewDiscardLogger())

	err := svc.DeleteURL("alias")
	require.Error(t, err)
	assert.Equal(t, 1, ca.deleteCalls, "инвалидация обязана произойти независимо от исхода")
}
