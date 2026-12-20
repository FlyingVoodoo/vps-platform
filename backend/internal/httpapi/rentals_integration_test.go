package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

func TestPostgresRentals(t *testing.T) {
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
	scalar := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := tx.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	user := scalar("INSERT INTO public.users(email,password_hash,role) VALUES('u10@example.test','unused','user') RETURNING id")
	admin := scalar("INSERT INTO public.users(email,password_hash,role) VALUES('a10@example.test','unused','admin') RETURNING id")
	exec("INSERT INTO public.wallets(user_id) VALUES($1),($2)", user, admin)
	region := scalar("INSERT INTO public.regions(code,name) VALUES('r10','demo') RETURNING id")
	node := scalar("INSERT INTO public.compute_nodes(region_id,name) VALUES($1,'n10') RETURNING id", region)
	exec("INSERT INTO public.node_resources(node_id,total_cpu,total_ram,total_disk) VALUES($1,1,128,256)", node)
	plan := scalar("INSERT INTO public.plans(code,cpu,ram_mib,disk_mib) VALUES('p10',1,128,256) RETURNING id")
	exec("INSERT INTO public.plan_prices(plan_id,daily_price_minor,valid_from) VALUES($1,100,now()-interval '1 day')", plan)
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
	issue := func(id int64, role string) string {
		login, err := tokens.Issue(auth.User{ID: id, Role: role})
		if err != nil {
			t.Fatal(err)
		}
		return login.AccessToken
	}
	u, a := issue(user, "user"), issue(admin, "admin")
	call := func(token, method, path, body, key string, status int, code string) map[string]any {
		t.Helper()
		w := rentalCall(router, token, method, path, body, key)
		assertCode(t, w, status, code)
		for _, hidden := range []string{"request_id", "fingerprint", "replayed", "SQLSTATE"} {
			if strings.Contains(w.Body.String(), hidden) {
				t.Fatal(w.Body)
			}
		}
		var result map[string]any
		dec := json.NewDecoder(w.Body)
		dec.UseNumber()
		if err := dec.Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	get := func(token, path string) map[string]any {
		t.Helper()
		return call(token, "GET", path, "", "", 200, "")
	}
	const topKey = "086c7a2a-6dc0-4dc7-bfe3-baa415f106f4"
	const extendKey = "72981768-4f4b-47b2-bad2-f744f69850ca"
	const credit = `{"amount_minor":1000}`
	const days = `{"days":2}`
	top := fmt.Sprintf("users/%d/topup", user)
	rent := fmt.Sprintf(`{"region_id":%d,"plan_id":%d,"name":" vm ","days":3}`, region, plan)
	call(u, "POST", top, credit, topKey, 403, "forbidden")
	// Insufficient funds is detected after reservation and instance creation.
	call(u, "POST", "instances", rent, rentKey, 409, "insufficient_funds")
	if scalar("SELECT used_cpu+used_ram+used_disk FROM public.node_resources WHERE node_id=$1", node) != 0 || get(u, "instances")["total"] != json.Number("0") {
		t.Fatal("partial reservation")
	}
	if scalar("SELECT count(*) FROM public.instances WHERE user_id=$1", user) != 0 {
		t.Fatal("orphaned instance")
	}
	funded := call(a, "POST", top, credit, topKey, 200, "")
	rented := call(u, "POST", "instances", rent, rentKey, 201, "")
	vm := rented["instance"].(map[string]any)
	id := vm["id"].(json.Number)
	path := "instances/" + id.String()
	if vm["name"] != " vm " || vm["status"] != "active" || rented["wallet"].(map[string]any)["balance_minor"] != json.Number("700") {
		t.Fatal(rented)
	}
	if scalar("SELECT count(*) FROM public.node_resources WHERE node_id=$1 AND used_cpu=1 AND used_ram=128 AND used_disk=256", node) != 1 {
		t.Fatal("reservation missing")
	}
	call(a, "POST", "instances", rent, rentKey, 409, "idempotency_conflict")
	call(u, "POST", "instances", strings.Replace(rent, " vm ", "vm", 1), rentKey, 409, "idempotency_conflict")
	call(u, "POST", path+"/extend", days, topKey, 409, "idempotency_conflict")
	call(a, "GET", path, "", "", 404, "not_found")
	call(a, "GET", path+"/invoices", "", "", 404, "not_found")
	call(a, "PATCH", path, `{"name":"other"}`, "", 404, "not_found")
	call(a, "POST", path+"/extend", days, extendKey, 404, "not_found")
	call(a, "POST", path+"/terminate", "", "", 404, "not_found")
	if get(a, "instances")["total"] != json.Number("0") || get(a, "wallet/transactions")["total"] != json.Number("0") {
		t.Fatal("ownership leak")
	}
	extended := call(u, "POST", path+"/extend", days, extendKey, 200, "")
	if extended["invoice"].(map[string]any)["period_start"] != vm["rental"].(map[string]any)["ends_at"] {
		t.Fatal(extended)
	}
	if get(u, fmt.Sprintf("instances?status=active&region_id=%d&plan_id=%d&sort=-name", region, plan))["total"] != json.Number("1") {
		t.Fatal("missing instance")
	}
	for i := 0; i < 2; i++ {
		closed := call(u, "POST", path+"/terminate", "", "", 200, "")
		if closed["status"] != "terminated" {
			t.Fatal(closed)
		}
	}
	call(u, "PATCH", path, `{"name":"new"}`, "", 200, "")
	if get(u, path)["name"] != "new" {
		t.Fatal("rename lost")
	}
	if !reflect.DeepEqual(funded, call(a, "POST", top, credit, topKey, 200, "")) ||
		!reflect.DeepEqual(rented, call(u, "POST", "instances", rent, rentKey, 201, "")) ||
		!reflect.DeepEqual(extended, call(u, "POST", path+"/extend", days, extendKey, 200, "")) {
		t.Fatal("replay changed snapshot")
	}
	call(u, "POST", path+"/extend", days, "54bd2cf2-95e3-48bf-b154-75153dacfc54", 409, "rental_not_active")
	invoices := get(u, path+"/invoices?sort=id")["items"].([]any)
	if len(invoices) != 2 || !reflect.DeepEqual(invoices[0], rented["invoice"]) || !reflect.DeepEqual(invoices[1], extended["invoice"]) {
		t.Fatal(invoices)
	}
	page := get(u, path+"/invoices?offset=3")
	if page["total"] != json.Number("2") || len(page["items"].([]any)) != 0 || get(u, "wallet/transactions?kind=charge")["total"] != json.Number("2") || get(u, "wallet")["balance_minor"] != json.Number("500") {
		t.Fatal("incorrect billing")
	}
	call(u, "POST", "admin/maintenance/rentals/expire", "{}", "", 403, "forbidden")
	call(a, "POST", "admin/maintenance/rentals/expire", "{}", "", 200, "")
	exec("UPDATE public.users SET disabled_at=now() WHERE id=$1", user)
	call(u, "POST", "instances", rent, rentKey, 403, "user_disabled")
	exec("RESET ROLE")
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	if scalar("SELECT used_cpu+used_ram+used_disk FROM public.node_resources WHERE node_id=$1", node) != 0 ||
		scalar("SELECT count(*) FROM public.instance_events WHERE instance_id=$1 AND kind='terminated'", id.String()) != 1 ||
		scalar("SELECT count(*) FROM public.operation_requests WHERE actor_id IN ($1,$2)", user, admin) != 3 {
		t.Fatal("duplicate effects or leaked key")
	}
}
