package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/go-chi/chi/v5"
)

type catalogRequest struct {
	resource string
	id       int64
	body     catalogBody
	query    database.ListOptions
	started  time.Time
}
type catalogKey struct{}

func registerCatalog(r chi.Router, a Auth, store database.Catalog, timeout time.Duration) {
	for resource := range schemas {
		path := "/api/v1/" + resource
		for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
			adminOnly := method != "GET" || resource == "nodes" || resource == "users"
			routes := r.With(validateCatalog(resource), a.RequireUser)
			if adminOnly {
				routes = routes.With(RequireAdmin)
			}
			handler := catalogHandler(store, timeout)
			if method == "GET" || method == "POST" {
				routes.Method(method, path, handler)
			}
			if method != "POST" {
				routes.Method(method, path+"/{id}", handler)
			}
		}
	}
}

func validateCatalog(resource string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			req := catalogRequest{resource: resource, started: time.Now().UTC()}
			if s := chi.URLParam(r, "id"); s != "" {
				id, ok := number(s)
				if !ok || id == 0 {
					writeError(w, 400, "validation_error")
					return
				}
				req.id = id
			}
			switch {
			case r.Method == "POST" || r.Method == "PATCH":
				var fields map[string]json.RawMessage
				if !decodeJSON(w, r, &fields) {
					return
				}
				if !req.body.parse(resource, r.Method == "POST", fields) {
					writeError(w, 400, "validation_error")
					return
				}
			case r.Method == "GET" && req.id == 0:
				if !emptyBody(w, r) {
					return
				}
				q, ok := parseList(resource, r.URL.RawQuery)
				if !ok {
					writeError(w, 400, "validation_error")
					return
				}
				req.query = q
			default:
				if !noInput(w, r) {
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), catalogKey{}, req)))
		})
	}
}

func catalogHandler(store database.Catalog, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req := r.Context().Value(catalogKey{}).(catalogRequest)
		actor, _ := CurrentUser(r.Context())
		admin := actor.Role == "admin"
		if !admin && req.query.Enabled != nil && !*req.query.Enabled {
			writeError(w, 403, "forbidden")
			return
		}
		if !admin && req.resource == "prices" && req.query.AsOf == nil {
			req.query.AsOf = &req.started
		}
		if req.body.password != "" {
			hash, err := auth.HashPassword(req.body.password)
			if err != nil {
				writeError(w, 500, "internal_error")
				return
			}
			req.body.PasswordHash = &hash
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		var result json.RawMessage
		var err error
		switch {
		case r.Method == "GET" && req.id == 0:
			result, err = store.List(ctx, req.resource, req.query, admin)
		case r.Method == "GET":
			result, err = store.Get(ctx, req.resource, req.id, admin)
		default:
			result, err = store.Write(ctx, actor.ID, req.resource, req.id, req.body.Changes, r.Method == "DELETE")
		}
		if err != nil {
			databaseError(w, err)
			return
		}
		switch r.Method {
		case "DELETE":
			w.WriteHeader(204)
		case "POST":
			writeJSON(w, 201, result)
		default:
			writeJSON(w, 200, result)
		}
	}
}

func databaseError(w http.ResponseWriter, err error) {
	var conflict database.Conflict
	switch {
	case errors.As(err, &conflict):
		writeError(w, 409, string(conflict))
	case errors.Is(err, database.ErrForbidden):
		writeError(w, 403, "forbidden")
	case errors.Is(err, database.ErrInvalid):
		writeError(w, 400, "validation_error")
	case errors.Is(err, database.ErrRetry):
		writeError(w, 503, "transaction_retry_exhausted")
	default:
		authError(w, err)
	}
}
