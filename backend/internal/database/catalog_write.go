package database

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Nil leaves a column unchanged. ValidToSet distinguishes omission from JSON null.
type Changes struct {
	Email, PasswordHash, Role, Code, Name *string
	Enabled, Disabled                     *bool
	CPU, RAM, Disk                        *int32
	RegionID, PlanID, DailyPrice          *int64
	ValidFrom, ValidTo                    *time.Time
	ValidToSet                            bool
}

type Conflict string

func (e Conflict) Error() string { return string(e) }

const (
	history  Conflict = "history_conflict"
	capacity Conflict = "capacity_conflict"
)

var ErrForbidden = errors.New("forbidden")
var ErrInvalid = errors.New("validation_error")
var ErrRetry = errors.New("transaction_retry_exhausted")

func writeFailure(err error) error {
	var conflict Conflict
	if errors.As(err, &conflict) || errors.Is(err, ErrInvalid) || errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrUnauthorized) {
		return err
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			switch pg.ConstraintName {
			case "users_email_key":
				return Conflict("email_conflict")
			case "regions_code_key", "plans_code_key":
				return Conflict("code_conflict")
			case "compute_nodes_name_key":
				return Conflict("name_conflict")
			}
		case "23P01":
			if pg.ConstraintName == "plan_prices_no_overlap" {
				return Conflict("price_overlap")
			}
		case "P1001":
			return ErrInvalid
		case "P1002":
			return auth.ErrNotFound
		case "P1003":
			return auth.ErrDisabled
		case "P1004":
			return ErrForbidden
		case "P1005":
			return Conflict("catalog_disabled")
		case "P1006":
			return Conflict("price_unavailable")
		case "P1007":
			return Conflict("insufficient_funds")
		case "P1008":
			return Conflict("insufficient_resources")
		case "P1009":
			return Conflict("rental_not_active")
		case "P1010":
			return Conflict("rental_expired")
		case "P1011":
			return Conflict("idempotency_conflict")
		case "P1012":
			return Conflict("amount_overflow")
		case "P1013":
			return Conflict("refresh_in_progress")
		case "P1014":
			return history
		case "P1015":
			return capacity
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return auth.ErrUnavailable
	}
	return classify(err)
}

// Write creates when id is zero. Deactivation is an ordinary partial update.
// Only an unused future price can be physically removed.
func (c Catalog) Write(ctx context.Context, actor int64, resource string, id int64, v Changes, remove bool) (json.RawMessage, error) {
	if remove {
		if id == 0 {
			return nil, ErrInvalid
		}
		enabled, disabled := false, true
		v = Changes{Enabled: &enabled, Disabled: &disabled}
	}
	return runWrite(ctx, c.DB, func(tx pgx.Tx) (json.RawMessage, error) {
		if err := lockAdmin(ctx, tx, actor, resource, id); err != nil {
			return nil, err
		}
		var key int64
		var err error
		switch resource {
		case "users":
			key, err = writeUser(ctx, tx, id, v)
		case "regions":
			key, err = writeRegion(ctx, tx, id, v)
		case "nodes":
			key, err = writeNode(ctx, tx, id, v)
		case "plans":
			key, err = writePlan(ctx, tx, id, v)
		case "prices":
			key, err = writePrice(ctx, tx, id, v, remove)
		default:
			return nil, ErrInvalid
		}
		if err != nil || remove {
			return nil, err
		}
		return readOne(ctx, tx, resource, key, true)
	})
}

// Retry the whole transaction only on explicit serialization/deadlock errors,
// including errors returned by COMMIT. Never publish an uncommitted result.
func runWrite(ctx context.Context, db CatalogDB, fn func(pgx.Tx) (json.RawMessage, error)) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, auth.ErrUnavailable
		}
		var result json.RawMessage
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var err error
			result, err = fn(tx)
			return err
		})
		if err == nil {
			return result, nil
		}
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || (pg.Code != "40001" && pg.Code != "40P01") {
			return nil, writeFailure(err)
		}
		if attempt == 2 {
			return nil, ErrRetry
		}
		delay := 20 + rand.IntN(31)
		if attempt == 1 {
			delay = 50 + rand.IntN(51)
		}
		select {
		case <-ctx.Done():
			return nil, auth.ErrUnavailable
		case <-time.After(time.Duration(delay) * time.Millisecond):
		}
	}
}

func lockAdmin(ctx context.Context, tx pgx.Tx, actor int64, resource string, id int64) error {
	// Acquire both user rows in ascending order even for simultaneous cross-edits.
	if resource == "users" && id > 0 && id < actor {
		var target int64
		if err := tx.QueryRow(ctx, "SELECT id FROM public.users WHERE id=$1 FOR UPDATE", id).Scan(&target); err != nil {
			return err
		}
	}
	sql := "SELECT role,disabled_at IS NOT NULL FROM public.users WHERE id=$1 FOR SHARE"
	if resource == "users" && id == actor {
		sql = "SELECT role,disabled_at IS NOT NULL FROM public.users WHERE id=$1 FOR UPDATE"
	}
	var role string
	var disabled bool
	err := tx.QueryRow(ctx, sql, actor).Scan(&role, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if disabled {
		return auth.ErrDisabled
	}
	if role != "admin" {
		return auth.ErrUnauthorized
	}
	return nil
}

func writeUser(ctx context.Context, tx pgx.Tx, id int64, v Changes) (int64, error) {
	if id == 0 {
		err := tx.QueryRow(ctx, `INSERT INTO public.users(email,password_hash,role) VALUES($1,$2,$3) RETURNING id`, v.Email, v.PasswordHash, v.Role).Scan(&id)
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, "INSERT INTO public.wallets(user_id) VALUES($1)", id)
		return id, err
	}
	err := tx.QueryRow(ctx, `UPDATE public.users SET email=coalesce($2,email),password_hash=coalesce($3,password_hash),
 role=coalesce($4,role),disabled_at=CASE $5::boolean WHEN true THEN coalesce(disabled_at,clock_timestamp())
 WHEN false THEN NULL ELSE disabled_at END WHERE id=$1 RETURNING id`, id, v.Email, v.PasswordHash, v.Role, v.Disabled).Scan(&id)
	return id, err
}

func writeRegion(ctx context.Context, tx pgx.Tx, id int64, v Changes) (int64, error) {
	var row pgx.Row
	if id == 0 {
		row = tx.QueryRow(ctx, `INSERT INTO public.regions(code,name,enabled) VALUES($1,$2,coalesce($3,true)) RETURNING id`, v.Code, v.Name, v.Enabled)
	} else {
		row = tx.QueryRow(ctx, `UPDATE public.regions SET name=coalesce($2,name),enabled=coalesce($3,enabled) WHERE id=$1 RETURNING id`, id, v.Name, v.Enabled)
	}
	err := row.Scan(&id)
	return id, err
}

func writeNode(ctx context.Context, tx pgx.Tx, id int64, v Changes) (int64, error) {
	if id == 0 {
		var region int64
		if err := tx.QueryRow(ctx, "SELECT id FROM public.regions WHERE id=$1 FOR SHARE", v.RegionID).Scan(&region); err != nil {
			return 0, err
		}
		err := tx.QueryRow(ctx, `INSERT INTO public.compute_nodes(region_id,name,enabled) VALUES($1,$2,coalesce($3,true)) RETURNING id`, region, v.Name, v.Enabled).Scan(&id)
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO public.node_resources(node_id,total_cpu,total_ram,total_disk) VALUES($1,$2,$3,$4)`, id, v.CPU, v.RAM, v.Disk)
		return id, err
	}
	err := tx.QueryRow(ctx, `UPDATE public.compute_nodes SET name=coalesce($2,name),enabled=coalesce($3,enabled) WHERE id=$1 RETURNING id`, id, v.Name, v.Enabled).Scan(&id)
	if err != nil || !v.hasResources() {
		return id, err
	}
	// UPDATE locks the resource row and rechecks the predicate after waiting.
	tag, err := tx.Exec(ctx, `UPDATE public.node_resources SET total_cpu=coalesce($2,total_cpu),
 total_ram=coalesce($3,total_ram),total_disk=coalesce($4,total_disk)
 WHERE node_id=$1 AND used_cpu<=coalesce($2,total_cpu) AND used_ram<=coalesce($3,total_ram)
 AND used_disk<=coalesce($4,total_disk)`, id, v.CPU, v.RAM, v.Disk)
	if err == nil && tag.RowsAffected() == 0 {
		return 0, capacity
	}
	return id, err
}

func (v Changes) hasResources() bool { return v.CPU != nil || v.RAM != nil || v.Disk != nil }

func writePlan(ctx context.Context, tx pgx.Tx, id int64, v Changes) (int64, error) {
	if id == 0 {
		err := tx.QueryRow(ctx, `INSERT INTO public.plans(code,cpu,ram_mib,disk_mib,enabled) VALUES($1,$2,$3,$4,coalesce($5,true)) RETURNING id`, v.Code, v.CPU, v.RAM, v.Disk, v.Enabled).Scan(&id)
		return id, err
	}
	if v.hasResources() {
		var changed, used bool
		err := tx.QueryRow(ctx, `SELECT (cpu,ram_mib,disk_mib) IS DISTINCT FROM
 (coalesce($2,cpu),coalesce($3,ram_mib),coalesce($4,disk_mib)) FROM public.plans WHERE id=$1 FOR UPDATE`, id, v.CPU, v.RAM, v.Disk).Scan(&changed)
		if err != nil {
			return 0, err
		}
		if changed {
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM public.instances WHERE plan_id=$1)", id).Scan(&used); err != nil {
				return 0, err
			}
			if used {
				return 0, history
			}
		}
	}
	err := tx.QueryRow(ctx, `UPDATE public.plans SET cpu=coalesce($2,cpu),ram_mib=coalesce($3,ram_mib),
 disk_mib=coalesce($4,disk_mib),enabled=coalesce($5,enabled) WHERE id=$1 RETURNING id`, id, v.CPU, v.RAM, v.Disk, v.Enabled).Scan(&id)
	return id, err
}

func writePrice(ctx context.Context, tx pgx.Tx, id int64, v Changes, remove bool) (int64, error) {
	var plan int64
	if id != 0 {
		// plan_id is immutable. Re-read the price after taking the parent lock.
		if err := tx.QueryRow(ctx, "SELECT plan_id FROM public.plan_prices WHERE id=$1", id).Scan(&plan); err != nil {
			return 0, err
		}
	} else {
		plan = *v.PlanID
	}
	if err := tx.QueryRow(ctx, "SELECT id FROM public.plans WHERE id=$1 FOR UPDATE", plan).Scan(&plan); err != nil {
		return 0, err
	}
	var from, now time.Time
	var to *time.Time
	var used bool
	if id != 0 {
		err := tx.QueryRow(ctx, `SELECT valid_from,valid_to,EXISTS(SELECT FROM public.invoices WHERE plan_price_id=$1)
 FROM public.plan_prices WHERE id=$1 FOR UPDATE`, id).Scan(&from, &to, &used)
		if err != nil {
			return 0, err
		}
	}
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return 0, err
	}
	if id != 0 && !from.After(now) {
		// Once sales have begun only a strict shortening into the future is legal.
		if remove || v.DailyPrice != nil || v.ValidFrom != nil || v.ValidTo == nil || !v.ValidTo.After(now) || (to != nil && !v.ValidTo.Before(*to)) {
			return 0, history
		}
	} else if used || v.ValidFrom != nil && v.ValidFrom.Before(now) {
		return 0, history
	}
	if remove {
		_, err := tx.Exec(ctx, "DELETE FROM public.plan_prices WHERE id=$1", id)
		return id, err
	}
	if v.ValidFrom != nil {
		from = *v.ValidFrom
	}
	if v.ValidToSet {
		to = v.ValidTo
	}
	if to != nil && !to.After(from) {
		return 0, ErrInvalid
	}
	if id == 0 {
		err := tx.QueryRow(ctx, `INSERT INTO public.plan_prices(plan_id,daily_price_minor,valid_from,valid_to)
 VALUES($1,$2,$3,$4) RETURNING id`, plan, v.DailyPrice, from, to).Scan(&id)
		return id, err
	}
	_, err := tx.Exec(ctx, `UPDATE public.plan_prices SET daily_price_minor=coalesce($2,daily_price_minor),
 valid_from=$3,valid_to=$4 WHERE id=$1`, id, v.DailyPrice, from, to)
	return id, err
}
