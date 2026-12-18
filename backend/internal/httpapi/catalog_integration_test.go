package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

func TestPostgresCatalog(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a dedicated migrated PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, dsn, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var adminID int64
	if err := tx.QueryRow(ctx, `INSERT INTO public.users(email,password_hash,role) VALUES('admin9@example.test','unused','admin') RETURNING id`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	exec("SET LOCAL ROLE vps_app")
	tokens, err := auth.NewTokens(strings.Repeat("x", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(database.AuthStore{DB: tx}, tokens)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(pool, Auth{Service: svc, Timeout: time.Second}, time.Second, database.Catalog{DB: tx})
	admin, err := tokens.Issue(auth.User{ID: adminID, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(token, method, path, body string, status int, code string) map[string]any {
		t.Helper()
		w := catalogCall(router, token, method, path, body)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		assertCode(t, w, status, code)
		if status == 204 {
			if w.Body.Len() != 0 {
				t.Fatal("unexpected response body")
			}
			return nil
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(w.Body.String(), "password") {
			t.Fatal("credential leak")
		}
		return result
	}
	a := admin.AccessToken
	create := func(resource, body string) string {
		t.Helper()
		return fmt.Sprintf("%.0f", call(a, "POST", resource, body, 201, "")["id"])
	}
	userBody := `{"email":" User9@example.test ","password":"Synthetic-only-42!","role":"user"}`
	uid := create("users", userBody)
	call(a, "POST", "users", userBody, 409, "email_conflict")
	var balance int64
	if err := tx.QueryRow(ctx, "SELECT balance_minor FROM public.wallets WHERE user_id=$1", uid).Scan(&balance); err != nil || balance != 0 {
		t.Fatalf("wallet %d %v", balance, err)
	}
	login, err := svc.Login(ctx, "user9@example.test", "Synthetic-only-42!")
	if err != nil {
		t.Fatal(err)
	}
	u := login.AccessToken
	rid := create("regions", `{"code":"r9","name":"A"}`)
	call(a, "POST", "regions", `{"code":"r9","name":"B"}`, 409, "code_conflict")
	call(a, "PATCH", "regions/"+rid, `{"name":"Updated"}`, 200, "")
	nodeBody := `{"region_id":` + rid + `,"name":"node9","total_cpu":8,"total_ram_mib":1024,"total_disk_mib":1024}`
	nid := create("nodes", nodeBody)
	call(a, "POST", "nodes", nodeBody, 409, "name_conflict")
	call(a, "POST", "nodes", strings.Replace(nodeBody, rid, "9223372036854775807", 1), 404, "not_found")
	call(a, "PATCH", "nodes/"+nid, `{"total_ram_mib":2048}`, 200, "")
	nodes := call(a, "GET", "nodes?region_id="+rid+"&enabled=true&sort=-name", "", 200, "")
	if nodes["total"] != float64(1) {
		t.Fatal(nodes)
	}
	pid := create("plans", `{"code":"p9","cpu":1,"ram_mib":128,"disk_mib":128}`)
	call(a, "PATCH", "plans/"+pid, `{"cpu":2}`, 200, "")
	exec("RESET ROLE")
	exec("UPDATE public.node_resources SET used_cpu=4 WHERE node_id=$1", nid)
	var normalized bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('public.v_instances') IS NOT NULL").Scan(&normalized); err != nil {
		t.Fatal(err)
	}
	if normalized {
		exec(`INSERT INTO public.instances(user_id,node_id,plan_id,name,created_at,terminated_at) VALUES($1,$2,$3,'demo',now(),now())`, uid, nid, pid)
	} else {
		exec(`INSERT INTO public.instances(user_id,node_id,plan_id,name,status,created_at,terminated_at) VALUES($1,$2,$3,'demo','terminated',now(),now())`, uid, nid, pid)
	}
	exec(`INSERT INTO public.plan_prices(plan_id,daily_price_minor,valid_from) VALUES($1,10,now()-interval '1 day')`, pid)
	exec("SET LOCAL ROLE vps_app")
	call(a, "PATCH", "nodes/"+nid, `{"name":"rollback","total_cpu":3}`, 409, "capacity_conflict")
	node := call(a, "GET", "nodes/"+nid, "", 200, "")
	if node["name"] != "node9" || node["resources"].(map[string]any)["total_ram_mib"] != float64(2048) {
		t.Fatal(node)
	}
	call(a, "PATCH", "plans/"+pid, `{"cpu":3}`, 409, "history_conflict")
	prices := "prices?plan_id=" + pid
	page := call(u, "GET", prices, "", 200, "")
	current := fmt.Sprintf("prices/%.0f", page["items"].([]any)[0].(map[string]any)["id"])
	call(a, "DELETE", current, "", 409, "history_conflict")
	call(a, "PATCH", current, `{"daily_price_minor":99}`, 409, "history_conflict")
	boundary := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	call(a, "PATCH", current, `{"valid_to":"`+boundary+`"}`, 200, "")
	call(a, "PATCH", current, `{"valid_to":null}`, 409, "history_conflict")
	future := `{"plan_id":` + pid + `,"daily_price_minor":20,"valid_from":"` + boundary + `"}`
	price := "prices/" + create("prices", future)
	call(a, "POST", "prices", future, 409, "price_overlap")
	if page = call(u, "GET", prices, "", 200, ""); page["total"] != float64(1) {
		t.Fatal(page)
	}
	call(a, "POST", "prices", `{"plan_id":`+pid+`,"daily_price_minor":5,"valid_from":"2000-01-01T00:00:00Z"}`, 409, "history_conflict")
	call(a, "PATCH", price, `{"valid_to":"2000-01-01T00:00:00Z"}`, 400, "validation_error")
	call(a, "PATCH", price, `{"daily_price_minor":10,"valid_to":null}`, 200, "")
	call(u, "GET", price, "", 200, "")
	page = call(u, "GET", prices+"&as_of="+boundary, "", 200, "")
	if page["total"] != float64(1) || page["items"].([]any)[0].(map[string]any)["valid_to"] != nil {
		t.Fatal(page)
	}
	page = call(a, "GET", prices+"&sort=-daily_price_minor&limit=1&offset=1", "", 200, "")
	if page["total"] != float64(2) || fmt.Sprintf("prices/%.0f", page["items"].([]any)[0].(map[string]any)["id"]) != price {
		t.Fatal(page)
	}
	page = call(a, "GET", prices+"&offset=999", "", 200, "")
	if page["total"] != float64(2) || len(page["items"].([]any)) != 0 {
		t.Fatal(page)
	}
	for _, path := range []string{"regions/" + rid, "nodes/" + nid, "plans/" + pid} {
		call(a, "DELETE", path, "", 204, "")
		call(a, "DELETE", path, "", 204, "")
		if call(a, "GET", path, "", 200, "")["enabled"] != false {
			t.Fatal(path)
		}
	}
	call(u, "GET", "regions/"+rid, "", 404, "not_found")
	call(u, "GET", "plans/"+pid, "", 404, "not_found")
	call(u, "GET", price, "", 404, "not_found")
	if call(u, "GET", prices, "", 200, "")["total"] != float64(0) {
		t.Fatal("hidden plan prices")
	}
	call(a, "DELETE", price, "", 204, "")
	call(a, "DELETE", price, "", 404, "not_found")
	user := "users/" + uid
	call(a, "DELETE", user, "", 204, "")
	disabled := call(a, "GET", user, "", 200, "")["disabled_at"]
	call(a, "DELETE", user, "", 204, "")
	if disabled == nil || call(a, "GET", user, "", 200, "")["disabled_at"] != disabled {
		t.Fatal("disabled_at changed")
	}
	call(u, "GET", "regions", "", 403, "user_disabled")
	page = call(a, "GET", "users?role=user&disabled=true&sort=-created_at", "", 200, "")
	if page["total"] != float64(1) || page["items"].([]any)[0].(map[string]any)["email"] != "user9@example.test" {
		t.Fatal(page)
	}
	call(a, "PATCH", user, `{"disabled":false,"role":"admin"}`, 200, "")
	call(u, "GET", "regions", "", 401, "unauthorized")
}
