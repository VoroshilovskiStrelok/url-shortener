// Package root обслуживает GET / — точку входа для браузера.
//
// Корень занят API (POST / создаёт ссылку), а статику отдаёт Nginx из
// /opt/petproject/app/static, поэтому приложение не отдаёт страницу само,
// а лишь перенаправляет на неё. Так браузер пользователя видит страницу,
// а контракт POST / остаётся неизменным.
package root

import "net/http"

// IndexPath — путь к странице, которую обслуживает Nginx.
const IndexPath = "/static/index.html"

// New возвращает обработчик GET /.
func New() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, IndexPath, http.StatusFound)
	}
}
