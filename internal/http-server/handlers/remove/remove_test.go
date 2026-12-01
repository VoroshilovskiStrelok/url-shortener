package remove_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"url-shortener/internal/http-server/handlers/remove"
	"url-shortener/internal/lib/logger/handlers/slogdiscard"
	"url-shortener/internal/storage"
)

// stubDeleter — простая заглушка вместо mockery-мока: обработчику нужен
// ровно один метод, генерировать мок ради него не оправдано.
type stubDeleter struct {
	err    error
	alias  string
	called bool
}

func (s *stubDeleter) DeleteURL(alias string) error {
	s.called = true
	s.alias = alias

	return s.err
}

func TestRemoveHandler(t *testing.T) {
	cases := []struct {
		name       string
		alias      string
		deleterErr error
		wantCode   int
	}{
		{
			name:     "Success",
			alias:    "test_alias",
			wantCode: http.StatusOK,
		},
		{
			name:       "Not found",
			alias:      "missing",
			deleterErr: storage.ErrURLNotFound,
			wantCode:   http.StatusNotFound,
		},
		{
			name:       "Internal error",
			alias:      "test_alias",
			deleterErr: errors.New("db is down"),
			wantCode:   http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deleter := &stubDeleter{err: tc.deleterErr}

			r := chi.NewRouter()
			r.Delete("/{alias}", remove.New(slogdiscard.NewDiscardLogger(), deleter))

			req, err := http.NewRequest(http.MethodDelete, "/"+tc.alias, nil)
			require.NoError(t, err)

			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)

			assert.Equal(t, tc.wantCode, rr.Code)
			assert.True(t, deleter.called)
			assert.Equal(t, tc.alias, deleter.alias)
		})
	}
}
