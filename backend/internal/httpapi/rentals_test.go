package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

const rentKey = "0ba3d446-2cfb-4e31-b07f-5a7187f293b4"

func rentalCall(router http.Handler, token, method, path, body string, keys ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, key := range keys {
		if key != "" {
			r.Header.Add("Idempotency-Key", key)
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestRentalValidation(t *testing.T) {
	a, _, _ := authFixture(t)
	router := NewRouter(pingFunc(func(context.Context) error { return nil }), a, time.Second, database.Catalog{})
	const rent = `{"name":"vm","plan_id":1,"region_id":2,"days":365}`
	for _, keys := range [][]string{nil, {"invalid"}, {rentKey, rentKey}} {
		assertCode(t, rentalCall(router, "", "POST", "instances", rent, keys...), 400, "validation_error")
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "instances", `{"name":"vm","plan_id":1,"region_id":1,"days":1,"user_id":2}`},
		{"POST", "instances", `{"name":"vm","plan_id":null,"region_id":1,"days":2}`},
		{"POST", "instances/0/extend", `{"days":1}`},
		{"POST", "instances/1/extend", `{"days":366}`},
		{"POST", "instances/1/extend", `{"days":1.5}`},
		{"POST", "instances/1/terminate", "{}"},
		{"PATCH", "instances/1", `{"name":"   "}`},
		{"GET", "instances?status=unknown", ""},
		{"GET", "instances/1/invoices?sort=name", ""},
		{"GET", "wallet/transactions?kind=other", ""},
		{"GET", "wallet?user_id=2", ""},
		{"POST", "users/1/topup", `{"amount_minor":9223372036854775808}`},
		{"POST", "users/1/topup", `{"amount_minor":0}`},
		{"POST", "admin/maintenance/rentals/expire", `{"limit":null}`},
		{"POST", "admin/maintenance/rentals/expire", "null"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			assertCode(t, rentalCall(router, "", tc.method, tc.path, tc.body, rentKey), 400, "validation_error")
		})
	}
	assertCode(t, rentalCall(router, "", "POST", "instances", rent, rentKey), 401, "unauthorized")
}
