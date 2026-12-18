package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/go-chi/chi/v5"
)

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type rentalRequest struct {
	database.RentalCommand
	query database.ListOptions
}
type rentalKey struct{}

func registerRentals(r chi.Router, a Auth, store database.Rentals, timeout time.Duration) {
	for _, route := range []struct{ method, path, op string }{
		{"GET", "instances", "instances"},
		{"POST", "instances", "rent"},
		{"GET", "instances/{id}", "instance"},
		{"PATCH", "instances/{id}", "rename"},
		{"POST", "instances/{id}/extend", "extend"},
		{"POST", "instances/{id}/terminate", "terminate"},
		{"GET", "instances/{id}/invoices", "invoices"},
		{"GET", "wallet", "wallet"},
		{"GET", "wallet/transactions", "transactions"},
		{"POST", "users/{id}/topup", "topup"},
		{"POST", "admin/maintenance/rentals/expire", "expire"},
	} {
		routes := r.With(validateRental(route.op), a.RequireUser)
		switch route.op {
		case "topup", "expire":
			routes = routes.With(RequireAdmin)
		case "instance", "rename", "extend", "terminate", "invoices":
			routes = routes.With(a.RequireInstanceOwner)
		}
		routes.MethodFunc(route.method, "/api/v1/"+route.path, func(w http.ResponseWriter, r *http.Request) {
			req := r.Context().Value(rentalKey{}).(rentalRequest)
			actor, _ := CurrentUser(r.Context())
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			var result json.RawMessage
			var err error
			if r.Method == "GET" {
				result, err = store.Read(ctx, actor.ID, req.Operation, req.ID, req.query)
			} else {
				result, err = store.Execute(ctx, actor.ID, req.RentalCommand)
			}
			if err != nil {
				databaseError(w, err)
				return
			}
			status := 200
			if req.Operation == "rent" {
				status = 201
			}
			writeJSON(w, status, result)
		})
	}
}

func validateRental(op string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req rentalRequest
			req.Operation = op
			if raw := chi.URLParam(r, "id"); raw != "" {
				id, ok := number(raw)
				if !ok || id == 0 {
					writeError(w, 400, "validation_error")
					return
				}
				req.ID = id
			}
			if op == "rent" || op == "extend" || op == "topup" {
				keys := r.Header.Values("Idempotency-Key")
				if len(keys) != 1 || !uuidPattern.MatchString(keys[0]) {
					writeError(w, 400, "validation_error")
					return
				}
				req.Key = keys[0]
			}
			switch op {
			case "instances", "transactions", "invoices":
				if !emptyBody(w, r) {
					return
				}
				q, ok := parseList(op, r.URL.RawQuery)
				if !ok {
					writeError(w, 400, "validation_error")
					return
				}
				req.query = q
			case "wallet", "instance", "terminate":
				if !noInput(w, r) {
					return
				}
			default:
				var fields map[string]json.RawMessage
				if !decodeJSON(w, r, &fields) {
					return
				}
				if !req.parse(fields) {
					writeError(w, 400, "validation_error")
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), rentalKey{}, req)))
		})
	}
}

func (req *rentalRequest) parse(f map[string]json.RawMessage) bool {
	var b catalogBody
	switch req.Operation {
	case "expire":
		req.Limit = 20
		if len(f) == 0 {
			return f != nil
		}
		return len(f) == 1 && string(f["limit"]) != "null" && json.Unmarshal(f["limit"], &req.Limit) == nil && req.Limit >= 1 && req.Limit <= 100
	case "topup":
		return len(f) == 1 && json.Unmarshal(f["amount_minor"], &req.Amount) == nil && req.Amount > 0
	case "rent", "rename":
		if !b.field("name", f["name"]) {
			return false
		}
		req.Name = *b.Name
		if req.Operation == "rename" {
			return len(f) == 1
		}
		if len(f) != 4 || !b.field("region_id", f["region_id"]) || !b.field("plan_id", f["plan_id"]) {
			return false
		}
		req.RegionID, req.PlanID = *b.RegionID, *b.PlanID
	case "extend":
		if len(f) != 1 {
			return false
		}
	default:
		return false
	}
	return json.Unmarshal(f["days"], &req.Days) == nil && req.Days >= 1 && req.Days <= 365
}
