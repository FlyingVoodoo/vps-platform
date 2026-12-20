package database

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
)

func TestPostgresAuth(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a dedicated migrated PostgreSQL 16 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := Open(ctx, dsn, 2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Fatal("test database unavailable")
	}
	var timezone string
	if err := pool.QueryRow(ctx, "SHOW timezone").Scan(&timezone); err != nil || timezone != "UTC" {
		t.Fatalf("timezone=%q err=%v", timezone, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	hash, err := auth.HashPassword("Synthetic-password-42!")
	if err != nil {
		t.Fatal(err)
	}
	suffix := time.Now().UTC().Format("150405000000000")
	email := "issue8-" + suffix + "@example.test"
	var userID, regionID, nodeID, planID, instanceID int64
	if err := tx.QueryRow(ctx, `INSERT INTO public.users (email,password_hash,role) VALUES ($1,$2,'user') RETURNING id`, email, hash).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public.wallets (user_id) VALUES ($1)`, userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO public.regions (code,name) VALUES ($1,'synthetic region') RETURNING id`, "r8-"+suffix).Scan(&regionID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO public.compute_nodes (region_id,name) VALUES ($1,$2) RETURNING id`, regionID, "n8-"+suffix).Scan(&nodeID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO public.plans (code,cpu,ram_mib,disk_mib) VALUES ($1,1,1024,1024) RETURNING id`, "p8-"+suffix).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	// Migration 006 derives status from terminated_at.
	var normalized bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('public.v_instances') IS NOT NULL").Scan(&normalized); err != nil {
		t.Fatal(err)
	}
	insertInstance := `INSERT INTO public.instances (user_id,node_id,plan_id,name,status,created_at) VALUES ($1,$2,$3,'synthetic instance','active',now()) RETURNING id`
	if normalized {
		insertInstance = `INSERT INTO public.instances(user_id,node_id,plan_id,name,created_at) VALUES($1,$2,$3,'synthetic instance',now()) RETURNING id`
	}
	if err := tx.QueryRow(ctx, insertInstance, userID, nodeID, planID).Scan(&instanceID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE vps_app"); err != nil {
		t.Fatal(err)
	}
	store := AuthStore{DB: tx}
	u, err := store.UserByEmail(ctx, email)
	if err != nil || u.ID != userID || u.PasswordHash != hash || u.Role != "user" {
		t.Fatalf("user lookup: %v", err)
	}
	if _, err := store.UserByEmail(ctx, `' OR true --`); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("unsafe email lookup: %v", err)
	}
	if _, err := store.UserByID(ctx, 0); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("missing user: %v", err)
	}
	if owned, err := store.OwnsInstance(ctx, userID, instanceID); err != nil || !owned {
		t.Fatalf("owner: %v", err)
	}
	if owned, err := store.OwnsInstance(ctx, userID+1, instanceID); err != nil || owned {
		t.Fatalf("foreign instance: %v", err)
	}
	if owned, err := store.OwnsInstance(ctx, userID, 0); err != nil || owned {
		t.Fatalf("absent instance: %v", err)
	}
	tokens, err := auth.NewTokens(strings.Repeat("s", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(store, tokens)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Login(ctx, "  "+strings.ToUpper(email)+"  ", "Synthetic-password-42!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, result.AccessToken); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE public.users SET role='admin' WHERE id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, result.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("role change: %v", err)
	}
	result, err = svc.Login(ctx, email, "Synthetic-password-42!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE public.users SET disabled_at=now() WHERE id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, result.AccessToken); !errors.Is(err, auth.ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := svc.Login(ctx, email, "wrong"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("password priority: %v", err)
	}
	if _, err := svc.Login(ctx, email, "Synthetic-password-42!"); !errors.Is(err, auth.ErrDisabled) {
		t.Fatalf("disabled login: %v", err)
	}
}
