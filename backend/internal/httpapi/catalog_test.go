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

func catalogCall(router http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestCatalogGuards(t *testing.T) {
	a, s, tokens := authFixture(t)
	router := NewRouter(pingFunc(func(context.Context) error { return nil }), a, time.Second, database.Catalog{})
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "users?role=root", ""}, {"GET", "users?disabled=1", ""}, {"GET", "plans?enabled=true&enabled=false", ""},
		{"GET", "regions?offset=-1", ""}, {"GET", "nodes?limit=101", ""}, {"GET", "nodes?limit=0", ""},
		{"GET", "nodes?sort=cpu", ""}, {"GET", "prices?sort=-id%20desc", ""}, {"GET", "prices?plan_id=0", ""},
		{"GET", "prices?as_of=2025-01-01T00:00:00%2B01:00", ""}, {"GET", "users?enabled=true", ""},
		{"GET", "plans/1?limit=1", ""}, {"GET", "plans/0", ""}, {"GET", "plans/9223372036854775808", ""},
		{"DELETE", "users/1", "{}"}, {"GET", "regions", "{}"}, {"PATCH", "plans/1", "{}"},
		{"PATCH", "plans/1", `{"code":"x"}`}, {"PATCH", "regions/1", `{"name":" "}`}, {"PATCH", "regions/1", `{"enabled":null}`},
		{"POST", "regions", `{"code":"BAD","name":"x"}`}, {"POST", "users", `{"email":"e@example.test","password":"short","role":"admin"}`},
		{"PATCH", "users/1", `{"email":"bad"}`}, {"PATCH", "users/1", `{"password_hash":"bad"}`},
		{"POST", "nodes", `{"name":"n"}`}, {"PATCH", "nodes/1", `{"used_cpu":1}`}, {"PATCH", "nodes/1", `{"total_cpu":2147483648}`},
		{"PATCH", "prices/1", `{"daily_price_minor":1.5}`}, {"PATCH", "prices/1", `{"valid_from":"2027-01-01T00:00:00Z","valid_to":"2026-01-01T00:00:00Z"}`},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			assertCode(t, catalogCall(router, "", tc.method, tc.path, tc.body), 400, "validation_error")
		})
	}
	assertCode(t, catalogCall(router, "", "GET", "regions", ""), 401, "unauthorized")
	token, err := tokens.Issue(s.user)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"users", "nodes/42", "plans?enabled=false", "regions?enabled=false"} {
		assertCode(t, catalogCall(router, token.AccessToken, "GET", path, ""), 403, "forbidden")
	}
	for resource := range schemas {
		assertCode(t, catalogCall(router, token.AccessToken, "DELETE", resource+"/1", ""), 403, "forbidden")
	}
}
