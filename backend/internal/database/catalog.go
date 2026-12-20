package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type CatalogDB interface {
	Queryer
	Begin(context.Context) (pgx.Tx, error)
}

type Catalog struct{ DB CatalogDB }

type ListOptions struct {
	Limit, Offset            int64
	Sort, Role, Status, Kind string
	Enabled, Disabled        *bool
	RegionID, PlanID         *int64
	AsOf                     *time.Time
}

// Keep projections explicit: users also contains credentials and internal fields.
// UTC formatting preserves PostgreSQL's microsecond precision and the API's Z suffix.
type projection struct {
	columns, from, sorts string
}

var projections = map[string]projection{
	"users": {`t.id,t.email,t.role,
 to_char(t.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS created_at,
 to_char(t.disabled_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS disabled_at`,
		"public.users t", "id email created_at"},
	"regions": {"t.id,t.code,t.name,t.enabled", "public.regions t", "id code name"},
	"plans":   {"t.id,t.code,t.cpu,t.ram_mib,t.disk_mib,t.enabled", "public.plans t", "id code cpu"},
	"nodes": {`t.id,t.region_id,t.name,t.enabled,json_build_object(
 'total_cpu',r.total_cpu,'total_ram_mib',r.total_ram,'total_disk_mib',r.total_disk,
 'used_cpu',r.used_cpu,'used_ram_mib',r.used_ram,'used_disk_mib',r.used_disk) AS resources`,
		"public.compute_nodes t JOIN public.node_resources r ON r.node_id=t.id", "id name"},
	"prices": {`t.id,t.plan_id,t.daily_price_minor,
 to_char(t.valid_from AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS valid_from,
 to_char(t.valid_to AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS valid_to`,
		"public.plan_prices t JOIN public.plans p ON p.id=t.plan_id", "id valid_from daily_price_minor"},
}

func orderBy(resource, sort string) string {
	p, ok := projections[resource]
	if !ok {
		p = rentalViews[resource]
	}
	for _, col := range strings.Fields(p.sorts) {
		if sort == col {
			return col + " ASC NULLS LAST, id ASC"
		}
		if sort == "-"+col {
			return col + " DESC NULLS LAST, id ASC"
		}
	}
	return ""
}

func ValidSort(resource, sort string) bool { return orderBy(resource, sort) != "" }

func visibility(resource string, admin bool) string {
	if admin {
		return "TRUE"
	}
	switch resource {
	case "regions", "plans":
		return "t.enabled"
	case "prices":
		return "p.enabled"
	default:
		return "FALSE"
	}
}

func readOne(ctx context.Context, db Queryer, resource string, id int64, admin bool) (json.RawMessage, error) {
	p := projections[resource]
	sql := "SELECT row_to_json(item) FROM (SELECT " + p.columns + " FROM " + p.from + " WHERE t.id=$1 AND " + visibility(resource, admin) + ") item"
	var result json.RawMessage
	err := db.QueryRow(ctx, sql, id).Scan(&result)
	return result, err
}

func (c Catalog) Get(ctx context.Context, resource string, id int64, admin bool) (json.RawMessage, error) {
	result, err := readOne(ctx, c.DB, resource, id, admin)
	return result, classify(err)
}

func (c Catalog) List(ctx context.Context, resource string, q ListOptions, admin bool) (json.RawMessage, error) {
	return listPage(ctx, c.DB, projections[resource], q, orderBy(resource, q.Sort), visibility(resource, admin))
}

func listPage(ctx context.Context, db Queryer, p projection, q ListOptions, order, where string, extra ...any) (json.RawMessage, error) {
	if order == "" {
		return nil, errors.New("invalid sort")
	}
	args := append([]any{q.Limit, q.Offset}, extra...)
	filter := func(condition string, value any) {
		args = append(args, value)
		where += " AND " + fmt.Sprintf(condition, len(args))
	}
	if q.Status != "" {
		filter("t.status=$%d", q.Status)
	}
	if q.Kind != "" {
		filter("t.kind=$%d", q.Kind)
	}
	if q.Role != "" {
		filter("t.role=$%d", q.Role)
	}
	if q.Disabled != nil {
		filter("(t.disabled_at IS NOT NULL)=$%d", *q.Disabled)
	}
	if q.Enabled != nil {
		filter("t.enabled=$%d", *q.Enabled)
	}
	if q.RegionID != nil {
		filter("t.region_id=$%d", *q.RegionID)
	}
	if q.PlanID != nil {
		filter("t.plan_id=$%d", *q.PlanID)
	}
	if q.AsOf != nil {
		filter("tstzrange(t.valid_from,t.valid_to,'[)') @> $%d::timestamptz", *q.AsOf)
	}
	// A separate count within the same statement also works beyond the last page.
	sql := `WITH filtered AS NOT MATERIALIZED (SELECT ` + p.columns + " FROM " + p.from + " WHERE " + where + `),
 page AS (SELECT * FROM filtered ORDER BY ` + order + ` LIMIT $1 OFFSET $2)
 SELECT json_build_object('items',COALESCE((SELECT json_agg(page ORDER BY ` + order + `) FROM page),'[]'),
 'total',(SELECT count(*) FROM filtered),'limit',$1::bigint,'offset',$2::bigint)`
	var result json.RawMessage
	err := db.QueryRow(ctx, sql, args...).Scan(&result)
	return result, classify(err)
}
