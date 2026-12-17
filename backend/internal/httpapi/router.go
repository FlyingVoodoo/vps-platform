package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// NewRouter registers the endpoints delivered by #8. CRUD/business routes in
// #9–#11 must use Auth.RequireUser and the appropriate role/ownership guards.
func NewRouter(db Pinger, auth Auth, timeout time.Duration) chi.Router {
	r := chi.NewRouter()
	r.Use(recoverPanic)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeError(w, 404, "not_found") })
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) { writeError(w, 404, "not_found") })
	r.Get("/healthz", health)
	r.Get("/readyz", readiness(db, timeout))
	r.Post("/api/v1/auth/login", auth.Login)
	return r
}

func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeError(w, 500, "internal_error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
