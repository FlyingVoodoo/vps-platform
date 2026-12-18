package database

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
)

type Rentals struct{ DB CatalogDB }

type RentalCommand struct {
	Operation                    string
	ID, RegionID, PlanID, Amount int64
	Days, Limit                  int
	Key, Name                    string
}

func (s Rentals) Execute(ctx context.Context, actor int64, cmd RentalCommand) (json.RawMessage, error) {
	return runWrite(ctx, s.DB, func(tx pgx.Tx) (json.RawMessage, error) {
		var row pgx.Row
		switch cmd.Operation {
		case "rent":
			row = tx.QueryRow(ctx, "SELECT result FROM public.rent_instance($1,$2,$3,$4,$5,$6)", actor, cmd.Key, cmd.RegionID, cmd.PlanID, cmd.Name, cmd.Days)
		case "extend":
			row = tx.QueryRow(ctx, "SELECT result FROM public.extend_rental($1,$2,$3,$4)", actor, cmd.Key, cmd.ID, cmd.Days)
		case "terminate":
			row = tx.QueryRow(ctx, "SELECT result FROM public.terminate_instance($1,$2)", actor, cmd.ID)
		case "topup":
			row = tx.QueryRow(ctx, "SELECT result FROM public.topup_wallet($1,$2,$3,$4)", actor, cmd.Key, cmd.ID, cmd.Amount)
		case "expire":
			row = tx.QueryRow(ctx, "SELECT result FROM public.expire_rentals($1,$2)", actor, cmd.Limit)
		case "rename":
			var disabled bool
			if err := tx.QueryRow(ctx, "SELECT disabled_at IS NOT NULL FROM public.users WHERE id=$1 FOR SHARE", actor).Scan(&disabled); err != nil {
				return nil, err
			}
			if disabled {
				return nil, auth.ErrDisabled
			}
			if _, err := tx.Exec(ctx, "UPDATE public.instances SET name=$1 WHERE id=$2 AND user_id=$3", cmd.Name, cmd.ID, actor); err != nil {
				return nil, err
			}
			return ownedInstance(ctx, tx, actor, cmd.ID)
		default:
			return nil, ErrInvalid
		}
		var result json.RawMessage
		if err := row.Scan(&result); err != nil {
			return nil, err
		}
		if len(result) == 0 || result[0] != '{' {
			return nil, errors.New("invalid operation result")
		}
		return result, nil
	})
}

// Only fixed column names from the projections below are interpolated.
func utcColumn(column string) string {
	return `to_char(` + column + ` AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`
}

var rentalViews = map[string]projection{
	"instances": {`t.id,t.user_id,t.node_id,t.plan_id,t.region_id,t.name,t.status,
 ` + utcColumn("t.created_at") + ` AS created_at,` + utcColumn("t.terminated_at") + ` AS terminated_at,
 json_build_object('id',r.id,'starts_at',` + utcColumn("r.starts_at") + `,
 'ends_at',` + utcColumn("r.ends_at") + `,'closed_at',` + utcColumn("r.closed_at") + `) AS rental`,
		`(SELECT i.id,i.user_id,i.node_id,i.plan_id,i.name,i.status,i.created_at,i.terminated_at,n.region_id FROM public.v_instances i JOIN public.compute_nodes n ON n.id=i.node_id) t
 JOIN public.rentals r ON r.instance_id=t.id`, "id created_at name"},
	"transactions": {`t.id,t.user_id,t.amount_minor,t.kind,t.invoice_id,` + utcColumn("t.created_at") + ` AS created_at`,
		"public.v_wallet_transactions t", "id created_at"},
	"invoices": {`t.id,t.rental_id,t.plan_price_id,` + utcColumn("t.period_start") + ` AS period_start,
 ` + utcColumn("t.period_end") + ` AS period_end,t.daily_price_minor,t.days,t.total_minor,` + utcColumn("t.created_at") + ` AS created_at`,
		`public.v_invoices t JOIN public.rentals r ON r.id=t.rental_id JOIN public.instances i ON i.id=r.instance_id`, "id created_at"},
}

// Before normalization (006) the same public columns live on the base tables.
func rentalProjection(ctx context.Context, db Queryer, resource string) (projection, error) {
	p, ok := rentalViews[resource]
	if !ok {
		return projection{}, ErrInvalid
	}
	var normalized bool
	if err := db.QueryRow(ctx, "SELECT to_regclass('public.v_instances') IS NOT NULL").Scan(&normalized); err != nil {
		return projection{}, err
	}
	if !normalized {
		p.from = strings.Replace(p.from, "public.v_", "public.", 1)
	}
	return p, nil
}

func ownedInstance(ctx context.Context, db Queryer, actor, id int64) (json.RawMessage, error) {
	p, err := rentalProjection(ctx, db, "instances")
	if err != nil {
		return nil, err
	}
	var result json.RawMessage
	err = db.QueryRow(ctx, "SELECT row_to_json(item) FROM (SELECT "+p.columns+" FROM "+p.from+" WHERE t.user_id=$1 AND t.id=$2) item", actor, id).Scan(&result)
	return result, err
}

func (s Rentals) Read(ctx context.Context, actor int64, resource string, id int64, q ListOptions) (json.RawMessage, error) {
	var result json.RawMessage
	var err error
	switch resource {
	case "wallet":
		err = s.DB.QueryRow(ctx, "SELECT json_build_object('user_id',user_id,'balance_minor',balance_minor,'currency','RUB') FROM public.wallets WHERE user_id=$1", actor).Scan(&result)
	case "instance":
		result, err = ownedInstance(ctx, s.DB, actor, id)
	default:
		p, err := rentalProjection(ctx, s.DB, resource)
		if err != nil {
			return nil, classify(err)
		}
		order := orderBy(resource, q.Sort)
		if resource == "invoices" {
			return listPage(ctx, s.DB, p, q, order, "i.user_id=$3 AND i.id=$4", actor, id)
		}
		return listPage(ctx, s.DB, p, q, order, "t.user_id=$3", actor)
	}
	return result, classify(err)
}
