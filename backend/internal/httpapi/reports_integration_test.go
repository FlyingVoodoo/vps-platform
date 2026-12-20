package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/jackc/pgx/v5"
)

const refreshPath = "admin/maintenance/revenue/refresh"

func TestPostgresReports(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a dedicated database with migrations 001–006")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, dsn, 2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	fixture, err := os.ReadFile("testdata/reports.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(fixture))
	exec("SET LOCAL ROLE vps_app")
	tokens, err := auth.NewTokens(strings.Repeat("x", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(database.AuthStore{DB: tx}, tokens)
	if err != nil {
		t.Fatal(err)
	}
	login, err := tokens.Issue(auth.User{ID: 50001, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(pool, Auth{Service: svc, Timeout: time.Second}, 2*time.Second, database.Catalog{DB: tx})
	const day = "from=2025-02-01T00:00:00Z&to=2025-02-02T00:00:00Z"
	const month = "from=2025-02-01T00:00:00Z&to=2025-03-01T00:00:00Z"
	for _, tc := range []struct {
		query       string
		total, rows int
		fields      map[string]any
	}{
		{"active-rentals?region_id=50001&user_id=50002", 1, 1, map[string]any{"id": 50001, "ends_at": "2025-02-04T00:00:00.000000Z"}},
		{"utilization?sort=-cpu_percent", 2, 2, map[string]any{"cpu_percent": 25, "total_cpu": 8, "used_cpu": 2}},
		{"utilization?enabled=false", 1, 1, map[string]any{"cpu_percent": 0, "id": 50002}},
		{"revenue?" + day + "&min_sales=2&region_id=50001", 1, 1, map[string]any{"month": "2025-02-01", "invoice_count": 2, "revenue_minor": 3000}},
		{"revenue?" + day + "&min_sales=3", 0, 0, nil},
		{"popular-plans?" + month + "&sort=-rental_count&limit=1&offset=1", 2, 1, map[string]any{"id": 50002, "rank": 1, "rental_count": 1}},
		{"inactive-users?disabled=false&sort=-id", 2, 2, map[string]any{"id": 50003, "disabled_at": nil}},
		{"expiring-rentals?from=2025-02-04T00:00:00Z&to=2025-02-05T00:00:00Z&user_id=50002", 1, 1, map[string]any{"id": 50001}},
		{"user-spend?" + month + "&user_id=50002", 1, 1, map[string]any{"spend_minor": 3000, "invoice_count": 2}},
		{"user-spend?" + month + "&limit=1&offset=1", 2, 1, map[string]any{"cumulative_spend_minor": 4500}},
		{"price-history?" + month + "&plan_id=50001", 1, 1, map[string]any{"previous_daily_price_minor": 800, "change_minor": 200, "valid_to": nil}},
		{"price-history?" + month + "&offset=100", 1, 0, nil},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := catalogCall(router, login.AccessToken, "GET", "reports/"+tc.query, "")
			assertCode(t, w, 200, "")
			var page struct {
				Items                []map[string]any
				Total, Limit, Offset int
			}
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			if page.Items == nil || page.Total != tc.total || len(page.Items) != tc.rows || page.Limit == 0 {
				t.Fatal(w.Body)
			}
			for k, v := range tc.fields {
				if n, ok := v.(int); ok {
					v = float64(n)
				}
				if got, ok := page.Items[0][k]; !ok || got != v {
					t.Fatalf("%s want %v, got %s", k, v, w.Body)
				}
			}
		})
	}
	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(context.Background())
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_xact_lock(7307,1)"); err != nil {
		t.Fatal(err)
	}
	refresh := func() *httptest.ResponseRecorder {
		return catalogCall(router, login.AccessToken, "POST", refreshPath, "")
	}
	assertCode(t, refresh(), 409, "refresh_in_progress")
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	w := refresh()
	assertCode(t, w, 200, "")
	var result struct {
		View      string
		Source    time.Time `json:"source_snapshot_at"`
		Refreshed time.Time `json:"refreshed_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.View != "mv_monthly_revenue" || result.Source.IsZero() || result.Refreshed.Before(result.Source) {
		t.Fatal(w.Body)
	}
	var revenue int64
	if err := tx.QueryRow(ctx, `SELECT revenue_minor FROM public.mv_monthly_revenue,public.mv_refresh_state
 WHERE region_id=50001 AND month='2025-02-01' AND source_snapshot_at=$1 AND refreshed_at=$2`, result.Source, result.Refreshed).Scan(&revenue); err != nil || revenue != 4500 {
		t.Fatalf("MV=%d err=%v", revenue, err)
	}
}
