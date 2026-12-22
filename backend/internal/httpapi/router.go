package httpapi

import (
	"net/http"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/go-chi/chi/v5"
)

func NewRouter(db Pinger, auth Auth, timeout time.Duration, catalog database.Catalog) chi.Router {
	r := chi.NewRouter()

	metrics, metricsHandler := newHTTPMetrics()

	r.Use(metrics.observe)
	r.Use(recoverPanic)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "not_found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "not_found")
	})

	r.Handle("/metrics", metricsHandler)
	r.Get("/healthz", health)
	r.Get("/readyz", readiness(db, timeout))
	r.Post("/api/v1/auth/login", auth.Login)

	registerCatalog(r, auth, catalog, timeout)
	registerRentals(r, auth, database.Rentals{DB: catalog.DB}, timeout)
	registerReports(r, auth, catalog, timeout)
	registerSwagger(r)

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
