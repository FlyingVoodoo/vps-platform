package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

type fakeStore struct {
	user                   auth.User
	err                    error
	email                  string
	owned                  bool
	ownerID, instanceID    int64
	reads, ownershipChecks int
}

func (s *fakeStore) UserByEmail(ctx context.Context, email string) (auth.User, error) {
	s.email = email
	return s.UserByID(ctx, 42)
}
func (s *fakeStore) UserByID(ctx context.Context, id int64) (auth.User, error) {
	if _, ok := ctx.Deadline(); !ok {
		return auth.User{}, errors.New("missing deadline")
	}
	s.reads++
	return s.user, s.err
}
func (s *fakeStore) OwnsInstance(ctx context.Context, userID, instanceID int64) (bool, error) {
	s.ownershipChecks++
	s.ownerID, s.instanceID = userID, instanceID
	return s.owned, s.err
}

func authFixture(t *testing.T) (Auth, *fakeStore, *auth.Tokens) {
	t.Helper()
	hash, err := auth.HashPassword("Synthetic-password-42!")
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{user: auth.User{ID: 42, Role: "user", PasswordHash: hash}, owned: true}
	tokens, err := auth.NewTokens(strings.Repeat("s", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := auth.NewService(store, tokens)
	if err != nil {
		t.Fatal(err)
	}
	return Auth{Service: service, Timeout: time.Second}, store, tokens
}

func assertCode(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status=%d body=%s want=%d", w.Code, w.Body, status)
	}
	if code != "" {
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body) != 2 || body["code"] != code || body["message"] == "" {
			t.Fatalf("body=%v", body)
		}
	}
}

func TestLogin(t *testing.T) {
	a, store, tokens := authFixture(t)
	router := NewRouter(pingFunc(func(context.Context) error { return nil }), a, time.Second, database.Catalog{})
	for _, tc := range []struct {
		name, body string
		err        error
		disabled   bool
		status     int
		code       string
	}{
		{"success", `{"email":"  DEMO@example.test  ","password":"Synthetic-password-42!"}`, nil, false, 200, ""},
		{"wrong password", `{"email":"demo@example.test","password":"wrong"}`, nil, false, 401, "invalid_credentials"},
		{"unknown email", `{"email":"demo@example.test","password":"Synthetic-password-42!"}`, auth.ErrNotFound, false, 401, "invalid_credentials"},
		{"disabled", `{"email":"demo@example.test","password":"Synthetic-password-42!"}`, nil, true, 403, "user_disabled"},
		{"disabled wrong password", `{"email":"demo@example.test","password":"wrong"}`, nil, true, 401, "invalid_credentials"},
		{"db down", `{"email":"demo@example.test","password":"Synthetic-password-42!"}`, auth.ErrUnavailable, false, 503, "database_unavailable"},
		{"internal", `{"email":"demo@example.test","password":"Synthetic-password-42!"}`, errors.New("secret SQL"), false, 500, "internal_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store.err, store.user.DisabledAt = tc.err, nil
			if tc.disabled {
				now := time.Now()
				store.user.DisabledAt = &now
			}
			r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			assertCode(t, w, tc.status, tc.code)
			if store.email != "demo@example.test" {
				t.Fatalf("email=%q", store.email)
			}
			if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "password") {
				t.Fatal("sensitive response")
			}
			if tc.status == 200 {
				var result auth.LoginResult
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if _, err := tokens.Verify(result.AccessToken); err != nil {
					t.Fatal(err)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("token may be cached")
				}
			}
		})
	}
}

func TestLoginValidation(t *testing.T) {
	a, store, _ := authFixture(t)
	for _, tc := range []struct{ body, contentType, query string }{
		{"", "application/json", ""}, {"null", "application/json", ""}, {"{}", "application/json", ""}, {"[]", "application/json", ""},
		{`{"email":null,"password":"a"}`, "application/json", ""},
		{`{"Email":"demo@example.test","password":"a"}`, "application/json", ""},
		{`{"email":"demo@example.test","password":null}`, "application/json", ""},
		{`{"email":"demo@example.test","password":"a","role":"admin"}`, "application/json", ""},
		{`{"email":"bad email","password":"a"}`, "application/json", ""},
		{`{"email":"demo@example.test","password":""}`, "application/json", ""},
		{`{"email":"demo@example.test","password":"a"} {}`, "application/json", ""},
		{`{"email":"demo@example.test","password":"a"}`, "text/plain", ""},
		{`{"email":"demo@example.test","password":"a"}`, "", ""},
		{"{\"email\":\"demo@example.test\",\"password\":\"\xff\"}", "application/json", ""},
		{`{"email":"demo@example.test","password":"a"}`, "application/json", "?x=1&x=2"},
		{`{"email":"demo@example.test","password":"` + strings.Repeat("a", 73) + `"}`, "application/json", ""},
		{strings.Repeat(" ", 17<<10) + `{}`, "application/json", ""},
	} {
		r := httptest.NewRequest("POST", "/api/v1/auth/login"+tc.query, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.contentType)
		w := httptest.NewRecorder()
		a.Login(w, r)
		assertCode(t, w, 400, "validation_error")
	}
	if store.reads != 0 {
		t.Fatal("invalid input reached database")
	}
}

func TestAuthorizationAndOwnership(t *testing.T) {
	a, store, tokens := authFixture(t)
	router := NewRouter(pingFunc(func(context.Context) error { return nil }), a, time.Second, database.Catalog{})
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, found := CurrentUser(r.Context())
		if !found || u.PasswordHash != "" {
			t.Error("unsafe principal")
		}
		w.WriteHeader(204)
	})
	router.With(a.RequireUser).Get("/protected", ok)
	router.With(a.RequireUser, RequireAdmin).Get("/admin", ok)
	router.With(ValidateInstanceID, a.RequireUser, a.RequireInstanceOwner).Get("/instances/{id}", ok)
	issued, _ := tokens.Issue(store.user)
	request := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	assertCode(t, request("/protected", ""), 401, "unauthorized")
	assertCode(t, request("/protected", "broken"), 401, "unauthorized")
	if store.reads != 0 {
		t.Fatal("bad token reached DB")
	}
	assertCode(t, request("/protected", issued.AccessToken), 204, "")
	assertCode(t, request("/admin", issued.AccessToken), 403, "forbidden")
	assertCode(t, request("/instances/7", issued.AccessToken), 204, "")
	if store.ownerID != 42 || store.instanceID != 7 {
		t.Fatal("incorrect ownership query arguments")
	}
	store.owned = false
	assertCode(t, request("/instances/7", issued.AccessToken), 404, "not_found")
	assertCode(t, request("/instances/999", issued.AccessToken), 404, "not_found")
	assertCode(t, request("/instances/no-id", ""), 400, "validation_error")
	store.user.Role = "admin"
	assertCode(t, request("/protected", issued.AccessToken), 401, "unauthorized")
	admin, _ := tokens.Issue(store.user)
	assertCode(t, request("/admin", admin.AccessToken), 204, "")
	assertCode(t, request("/instances/7", admin.AccessToken), 404, "not_found")
	now := time.Now()
	store.user.DisabledAt = &now
	assertCode(t, request("/protected", admin.AccessToken), 403, "user_disabled")
	store.user.DisabledAt = nil
	store.err = auth.ErrNotFound
	assertCode(t, request("/protected", admin.AccessToken), 401, "unauthorized")
	store.err = auth.ErrUnavailable
	assertCode(t, request("/protected", admin.AccessToken), 503, "database_unavailable")
	store.err = errors.New("private SQL diagnostic")
	assertCode(t, request("/protected", admin.AccessToken), 500, "internal_error")
	store.err = nil
	// Password changes intentionally do not revoke an existing token.
	store.user.PasswordHash = "new-hash"
	assertCode(t, request("/protected", admin.AccessToken), 204, "")
	r := httptest.NewRequest("GET", "/protected", nil)
	r.Header.Add("Authorization", "Bearer "+admin.AccessToken)
	r.Header.Add("Authorization", "Bearer "+admin.AccessToken)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	assertCode(t, w, 401, "unauthorized")
}
