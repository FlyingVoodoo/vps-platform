package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type pingFunc func(context.Context) error

func (f pingFunc) Ping(ctx context.Context) error { return f(ctx) }

func TestReadiness(t *testing.T) {
	for _, fail := range []bool{false, true} {
		called := false
		db := pingFunc(func(ctx context.Context) error {
			called = true
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("missing deadline")
			}
			if fail {
				return errors.New("secret database diagnostic")
			}
			return nil
		})
		w := httptest.NewRecorder()
		readiness(db, time.Second).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
		want := 200
		if fail {
			want = 503
		}
		if !called || w.Code != want || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("called=%v response=%v", called, w)
		}
	}
}

func TestReadinessTimeout(t *testing.T) {
	db := pingFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	w := httptest.NewRecorder()
	readiness(db, time.Millisecond).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("response=%v", w)
	}
}

func TestHealthInput(t *testing.T) {
	for _, tc := range []struct {
		url, body string
		status    int
	}{
		{"/healthz", "", 200}, {"/healthz?unknown=1", "", 400}, {"/healthz", "{}", 400},
	} {
		w := httptest.NewRecorder()
		health(w, httptest.NewRequest("GET", tc.url, strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("%s: %v", tc.url, w)
		}
	}
}
