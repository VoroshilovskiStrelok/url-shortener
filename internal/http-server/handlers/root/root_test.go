package root_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"url-shortener/internal/http-server/handlers/root"
)

// GET / должен перенаправлять в браузере на страницу, которую отдаёт Nginx.
// Регрессия: раньше корень возвращал голый текст "url-shortener", и в браузере
// это выглядело как «приложение не открывается».
func TestRootRedirectsToIndex(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	root.New().ServeHTTP(rr, req)

	assert.Equal(t, http.StatusFound, rr.Code)
	assert.Equal(t, root.IndexPath, rr.Header().Get("Location"))
}
