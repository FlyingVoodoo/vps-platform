package concurrency

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type session struct {
	*pgx.Conn
	ctx context.Context
	t   *testing.T
}

func (s session) run(q string) {
	s.t.Helper()
	if _, err := s.Exec(s.ctx, q); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
}

func (s session) scalar(q string) string {
	s.t.Helper()
	var v string
	if err := s.QueryRow(s.ctx, q).Scan(&v); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (s session) check(expr string) {
	s.t.Helper()
	if s.scalar("SELECT ("+expr+")::text") != "true" {
		s.t.Fatal(expr)
	}
}

func state(t *testing.T, err error, want string) {
	t.Helper()
	var e *pgconn.PgError
	if !errors.As(err, &e) || e.Code != want {
		t.Fatalf("expected %s, got %v", want, err)
	}
}

// The winner has completed its statement but still holds its transaction locks.
func (s session) finish(other session, query, end, code string) string {
	s.t.Helper()
	pid := other.PgConn().PID()
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		var v string
		err := other.QueryRow(other.ctx, query).Scan(&v)
		done <- result{v, err}
		close(done)
	}()
	defer func() {
		if s.t.Failed() {
			s.Conn.Close(context.Background())
			<-done
		}
	}()
	for s.scalar(fmt.Sprintf("SELECT (pg_backend_pid()=ANY(pg_blocking_pids(%d)))::text", pid)) != "true" {
		select {
		case early := <-done:
			s.t.Fatalf("no lock wait: %+v", early)
		case <-time.After(5 * time.Millisecond):
		}
	}
	s.run(end)
	got := <-done
	if code != "" {
		state(s.t, got.err, code)
	} else if got.err != nil {
		s.t.Fatal(got.err)
	}
	return got.value
}

func rent(user, key int, name string) string {
	return fmt.Sprintf("SELECT replayed::text FROM rent_instance(%d,'00000000-0000-0000-0000-%012d',1,1,'%s',1)", user, key, name)
}

func (s session) snapshot() string {
	var parts []string
	for _, table := range strings.Fields("users wallets wallet_transactions regions compute_nodes node_resources plans plan_prices instances rentals invoices instance_events audit_log operation_requests") {
		parts = append(parts, "(SELECT jsonb_agg(to_jsonb(x) ORDER BY to_jsonb(x)) FROM "+table+" x)")
	}
	return s.scalar("SELECT jsonb_build_array(" + strings.Join(parts, ",") + ")::text")
}

func TestReserve(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("PGDATABASE"), "vps_race") {
		t.Fatal("set PGDATABASE to a fresh vps_race* database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func() session {
		c, err := pgx.Connect(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		s := session{c, ctx, t}
		s.run("SET default_transaction_isolation='read committed'; SET statement_timeout='5s'; SET ROLE vps_owner")
		return s
	}
	a, b := open(), open()
	a.check("current_database() LIKE 'vps\\_race%' AND NOT EXISTS(SELECT FROM users) AND NOT EXISTS(SELECT FROM plans) AND NOT EXISTS(SELECT FROM regions)")
	a.run(`BEGIN;
 RESET ROLE; CREATE SCHEMA race_demo AUTHORIZATION vps_owner; SET ROLE vps_owner;
 CREATE TABLE race_demo.reservations(mib int);
 INSERT INTO users(id,email,password_hash,role) VALUES
 (1,'admin@example.test','!','admin'),(2,'a@example.test','!','user'),(3,'b@example.test','!','user');
 INSERT INTO wallets(user_id) VALUES(1),(2),(3);
 INSERT INTO regions(id,code,name) VALUES(1,'test','Test');
 INSERT INTO compute_nodes(id,region_id,name) VALUES(1,1,'only');
 INSERT INTO node_resources(node_id,total_cpu,total_ram,total_disk) VALUES(1,8,8192,102400);
 INSERT INTO plans(id,code,cpu,ram_mib,disk_mib) VALUES(1,'test',2,6144,10240);
 INSERT INTO plan_prices(plan_id,daily_price_minor,valid_from) VALUES(1,100,now()-interval '1 day');
 SELECT topup_wallet(1,gen_random_uuid(),2,10000);
 SELECT topup_wallet(1,gen_random_uuid(),3,10000);
 COMMIT;`)
	for round := 1; round <= 2; round++ {
		a.run("TRUNCATE race_demo.reservations")
		// Read barrier: neither client writes until both have checked capacity.
		for _, s := range []session{a, b} {
			s.run("BEGIN")
			s.check("(SELECT coalesce(sum(mib),0) FROM race_demo.reservations)+6144<=8192")
		}
		for _, s := range []session{a, b} {
			s.run("INSERT INTO race_demo.reservations VALUES(6144); COMMIT")
		}
		a.check("(SELECT sum(mib) FROM race_demo.reservations)=12288")
		winner := round + 1
		a.run("BEGIN; SET LOCAL ROLE vps_app")
		if a.scalar(rent(winner, round, "vm")) != "false" {
			t.Fatal("unexpected replay")
		}
		b.run("SET ROLE vps_app")
		a.finish(b, rent(5-winner, round+10, "vm"), "COMMIT", "P1008")
		b.run("SET ROLE vps_owner")
		a.check(fmt.Sprintf(`(SELECT (used_cpu,used_ram,used_disk)=(2,6144,10240) FROM node_resources)
  AND (SELECT count(*) FROM instances WHERE terminated_at IS NULL AND user_id=%d)=1
  AND (SELECT count(*) FROM rentals WHERE closed_at IS NULL)=1
  AND (SELECT count(*) FROM invoices)=%d
  AND (SELECT count(*) FROM wallet_transactions WHERE amount_minor=-100)=%d
  AND (SELECT count(*) FROM instance_events WHERE kind='created')=%d
  AND (SELECT count(*) FROM audit_log WHERE entity='instances' AND operation='INSERT')=%d
  AND (SELECT count(*) FROM operation_requests)=%d
  AND (SELECT balance_minor FROM wallets WHERE user_id=%d)=9900
  AND NOT EXISTS(SELECT FROM wallets w WHERE balance_minor<>(SELECT coalesce(sum(amount_minor),0) FROM wallet_transactions t WHERE t.user_id=w.user_id))`, winner, round, round, round, round, round+2, winner))
		a.run(fmt.Sprintf("SELECT terminate_instance(%d,(SELECT id FROM instances WHERE terminated_at IS NULL))", winner))
		a.check("(SELECT (used_cpu,used_ram,used_disk)=(0,0,0) FROM node_resources)")
		t.Logf("winner %d: unsafe 12288, safe 6144, P1008, released", winner)
		a, b = b, a
	}

	before := a.snapshot()
	a.run("BEGIN")
	a.run(rent(2, 30, "failure"))
	if a.snapshot() == before {
		t.Fatal("no change before rollback")
	}
	_, err := a.Exec(ctx, "SELECT 1/0")
	state(t, err, "22012")
	a.run("ROLLBACK")
	if b.snapshot() != before {
		t.Fatal("rollback changed data")
	}
	t.Log("rollback verified across 14 tables")

	for key := 31; key <= 33; key++ {
		q := rent(2, key, "same")
		a.run("BEGIN")
		a.run(q)
		switch key {
		case 31:
			if a.finish(b, q, "ROLLBACK", "") != "false" {
				t.Fatal("retry after rollback")
			}
		case 32:
			if a.finish(b, q, "COMMIT", "") != "true" {
				t.Fatal("missing replay")
			}
		case 33:
			a.finish(b, rent(2, key, "different"), "COMMIT", "P1011")
		}
		saved := a.snapshot()
		if b.scalar(q) != "true" || a.snapshot() != saved {
			t.Fatal("retry after lost response")
		}
		a.run("SELECT terminate_instance(2,(SELECT id FROM instances WHERE terminated_at IS NULL))")
	}
	t.Log("rollback retry, replay, conflict P1011 and lost response verified")

	for k, mode := range []string{"extend/terminate", "terminate/extend", "extend/expire", "expire/extend"} {
		a.run(rent(2, 40+k, "lease"))
		id := a.scalar("SELECT id::text FROM instances WHERE terminated_at IS NULL")
		extend := "SELECT replayed::text FROM extend_rental(2,gen_random_uuid()," + id + ",1)"
		terminate := "SELECT replayed::text FROM terminate_instance(2," + id + ")"
		expire := "SELECT result->>'processed' FROM expire_rentals(1,1)"
		balance := a.scalar("SELECT balance_minor::text FROM wallets WHERE user_id=2")
		// Only for the clock-boundary fixture, shorten the original paid period.
		if mode == "extend/expire" {
			a.run("UPDATE rentals SET ends_at=clock_timestamp()+interval '1 second' WHERE instance_id=" + id)
		} else if mode == "expire/extend" {
			a.run("UPDATE rentals SET starts_at=now()-interval '2 days', ends_at=now()-interval '1 day' WHERE instance_id=" + id)
		}
		a.run("BEGIN")
		switch mode {
		case "extend/terminate":
			a.run(extend)
			if a.finish(b, terminate, "COMMIT", "") != "false" {
				t.Fatal(mode)
			}
		case "terminate/extend":
			a.run(terminate)
			a.finish(b, extend, "COMMIT", "P1009")
		case "extend/expire":
			a.run(extend)
			// B still sees the old deadline. Start expire only once its cutoff includes it.
			for b.scalar("SELECT (clock_timestamp()>=ends_at)::text FROM rentals WHERE instance_id="+id) != "true" {
				time.Sleep(10 * time.Millisecond)
			}
			if a.finish(b, expire, "COMMIT", "") != "0" {
				t.Fatal(mode)
			}
			a.check("(SELECT closed_at IS NULL AND ends_at>now() FROM rentals WHERE instance_id=" + id + ")")
			a.run(terminate)
		case "expire/extend":
			if a.scalar(expire) != "1" {
				t.Fatal(mode)
			}
			a.finish(b, extend, "COMMIT", "P1009")
		}
		cost := 0
		if strings.HasPrefix(mode, "extend/") {
			cost = 100
		}
		a.check(fmt.Sprintf("(SELECT balance_minor FROM wallets WHERE user_id=2)=%s-%d", balance, cost))
		a.check("(SELECT (used_cpu,used_ram,used_disk)=(0,0,0) FROM node_resources)")
		t.Log(mode, "verified")
	}
}
