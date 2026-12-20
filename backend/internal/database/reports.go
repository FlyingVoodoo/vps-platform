package database

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type ReportOptions struct {
	Limit, Offset, MinSales  int64
	Sort                     string
	From, To                 *time.Time
	RegionID, UserID, PlanID *int64
	Enabled, Disabled        *bool
}

type report struct {
	sorts, sql string
}

const active = `SELECT id,user_id,email,instance_id,region_id,region_code,plan_id,
 to_char(starts_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS starts_at,
 to_char(ends_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS ends_at
 FROM public.v_active_rentals
 WHERE (@region::bigint IS NULL OR region_id=@region)
 AND (@user::bigint IS NULL OR user_id=@user)`

// Keep SQL and permitted sort identifiers together. Filters precede ranking
// and cumulative sums, but the date range must follow LAG for price history.
var reports = map[string]report{
	"active-rentals":   {"ends_at id", active},
	"expiring-rentals": {"ends_at id", active + " AND ends_at>=@start AND ends_at<@end"},
	"utilization": {"id cpu_percent", `SELECT id,region_id,name,enabled,
 total_cpu,total_ram_mib,total_disk_mib,used_cpu,used_ram_mib,used_disk_mib,
 cpu_percent,ram_percent,disk_percent FROM public.v_node_utilization
 WHERE (@region::bigint IS NULL OR region_id=@region)
 AND (@enabled::boolean IS NULL OR enabled=@enabled)`},
	"revenue": {"month revenue_minor", `SELECT n.region_id,
 date_trunc('month',b.created_at AT TIME ZONE 'UTC')::date AS month,
 count(*) AS invoice_count, public.checked_amount(sum(b.total_minor)) AS revenue_minor
 FROM public.v_invoices b JOIN public.rentals r ON r.id=b.rental_id
 JOIN public.instances i ON i.id=r.instance_id JOIN public.compute_nodes n ON n.id=i.node_id
 WHERE b.created_at>=@start AND b.created_at<@end
 AND (@region::bigint IS NULL OR n.region_id=@region)
 GROUP BY month,n.region_id HAVING count(*)>=@minimum`},
	"popular-plans": {"rank rental_count id", `SELECT p.id,p.code,count(*) AS rental_count,
 rank() OVER (ORDER BY count(*) DESC) AS rank
 FROM public.rentals r JOIN public.instances i ON i.id=r.instance_id
 JOIN public.plans p ON p.id=i.plan_id JOIN public.compute_nodes n ON n.id=i.node_id
 WHERE r.starts_at>=@start AND r.starts_at<@end
 AND (@region::bigint IS NULL OR n.region_id=@region) GROUP BY p.id`},
	"inactive-users": {"id created_at", `SELECT u.id,u.email,
 to_char(u.disabled_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS disabled_at,
 to_char(u.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS created_at
 FROM public.users u WHERE (@disabled::boolean IS NULL OR (u.disabled_at IS NOT NULL)=@disabled)
 AND NOT EXISTS (SELECT FROM public.instances i WHERE i.user_id=u.id AND i.terminated_at IS NULL)`},
	"user-spend": {"spend_minor id", `WITH spending AS (
 SELECT u.id,u.email,count(*) AS invoice_count,sum(b.total_minor) AS spend_minor
 FROM public.v_invoices b JOIN public.rentals r ON r.id=b.rental_id
 JOIN public.instances i ON i.id=r.instance_id JOIN public.users u ON u.id=i.user_id
 WHERE b.created_at>=@start AND b.created_at<@end
 AND (@user::bigint IS NULL OR u.id=@user) GROUP BY u.id)
 SELECT id,email,invoice_count,public.checked_amount(spend_minor) AS spend_minor,
 public.checked_amount(sum(spend_minor) OVER (ORDER BY spend_minor DESC,id ROWS UNBOUNDED PRECEDING))
 AS cumulative_spend_minor FROM spending`},
	"price-history": {"valid_from id", `WITH prices AS (
 SELECT id,plan_id,daily_price_minor,valid_from,valid_to,
 lag(daily_price_minor) OVER (PARTITION BY plan_id ORDER BY valid_from,id) AS previous_daily_price_minor
 FROM public.plan_prices WHERE @plan::bigint IS NULL OR plan_id=@plan)
 SELECT id,plan_id,daily_price_minor,previous_daily_price_minor,
 daily_price_minor-previous_daily_price_minor AS change_minor,
 to_char(valid_from AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS valid_from,
 to_char(valid_to AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS valid_to
 FROM prices WHERE valid_from>=@start AND valid_from<@end`},
}

func ReportOrder(name, sort string) string {
	tie := ", id ASC"
	if name == "revenue" {
		tie = ", month ASC, region_id ASC"
	}
	for _, col := range strings.Fields(reports[name].sorts) {
		switch sort {
		case col:
			return col + " ASC NULLS LAST" + tie
		case "-" + col:
			return col + " DESC NULLS LAST" + tie
		}
	}
	return ""
}

func (c Catalog) Report(ctx context.Context, name string, q ReportOptions) (json.RawMessage, error) {
	order := ReportOrder(name, q.Sort)
	if order == "" {
		return nil, ErrInvalid
	}
	// Both consumers see the same computed rows, even beyond the last page.
	sql := `WITH filtered AS MATERIALIZED (` + reports[name].sql + `),
 page AS (SELECT * FROM filtered ORDER BY ` + order + ` LIMIT @limit OFFSET @offset)
 SELECT json_build_object('items',coalesce((SELECT json_agg(page ORDER BY ` + order + `) FROM page),'[]'),
 'total',(SELECT count(*) FROM filtered),'limit',@limit::bigint,'offset',@offset::bigint)`
	args := pgx.NamedArgs{"limit": q.Limit, "offset": q.Offset, "minimum": q.MinSales,
		"region": q.RegionID, "user": q.UserID, "plan": q.PlanID, "enabled": q.Enabled, "disabled": q.Disabled,
		"start": q.From, "end": q.To}
	var result json.RawMessage
	err := c.DB.QueryRow(ctx, sql, args).Scan(&result)
	if err != nil {
		return nil, writeFailure(err)
	}
	return result, nil
}

func (c Catalog) RefreshRevenue(ctx context.Context, actor int64) (json.RawMessage, error) {
	return runWrite(ctx, c.DB, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
			return nil, err
		}
		var result json.RawMessage
		err := tx.QueryRow(ctx, "SELECT result FROM public.refresh_monthly_revenue($1)", actor).Scan(&result)
		return result, err
	})
}
