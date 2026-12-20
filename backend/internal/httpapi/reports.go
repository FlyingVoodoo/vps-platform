package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/go-chi/chi/v5"
)

type reportSpec struct {
	defaultSort, filters string
	period               bool
}

var reportSpecs = map[string]reportSpec{
	"active-rentals":   {"ends_at", "region_id user_id", false},
	"utilization":      {"id", "region_id enabled", false},
	"revenue":          {"month", "region_id min_sales", true},
	"popular-plans":    {"rank", "region_id", true},
	"inactive-users":   {"id", "disabled", false},
	"expiring-rentals": {"ends_at", "region_id user_id", true},
	"user-spend":       {"-spend_minor", "user_id", true},
	"price-history":    {"valid_from", "plan_id", true},
}

func parseReport(name, raw string) (database.ReportOptions, bool) {
	spec := reportSpecs[name]
	q := database.ReportOptions{Limit: 20, Sort: spec.defaultSort}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return q, false
	}
	allowed := strings.Fields("limit offset sort " + spec.filters)
	if spec.period {
		q.From, q.To = timestamp(params.Get("from")), timestamp(params.Get("to"))
		if q.From == nil || q.To == nil || !q.From.Before(*q.To) {
			return q, false
		}
		allowed = append(allowed, "from", "to")
	}
	for key, values := range params {
		if len(values) != 1 || !slices.Contains(allowed, key) {
			return q, false
		}
		v := values[0]
		switch key {
		case "from", "to":
			continue
		case "sort":
			q.Sort = v
		case "enabled", "disabled":
			if v != "true" && v != "false" {
				return q, false
			}
			b := v == "true"
			if key == "enabled" {
				q.Enabled = &b
			} else {
				q.Disabled = &b
			}
		default:
			n, ok := number(v)
			if !ok || n == 0 && key != "offset" && key != "min_sales" {
				return q, false
			}
			switch key {
			case "limit":
				if n > 100 {
					return q, false
				}
				q.Limit = n
			case "offset":
				q.Offset = n
			case "min_sales":
				q.MinSales = n
			case "region_id":
				q.RegionID = &n
			case "user_id":
				q.UserID = &n
			case "plan_id":
				q.PlanID = &n
			}
		}
	}
	return q, database.ReportOrder(name, q.Sort) != ""
}

type reportKey struct{}

func validateReport(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if name == "" {
				if noInput(w, r) {
					next.ServeHTTP(w, r)
				}
				return
			}
			if !emptyBody(w, r) {
				return
			}
			q, ok := parseReport(name, r.URL.RawQuery)
			if !ok {
				writeError(w, 400, "validation_error")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reportKey{}, q)))
		})
	}
}

func registerReports(r chi.Router, a Auth, store database.Catalog, timeout time.Duration) {
	handler := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			var result json.RawMessage
			var err error
			if r.Method == http.MethodPost {
				actor, _ := CurrentUser(ctx)
				result, err = store.RefreshRevenue(ctx, actor.ID)
			} else {
				result, err = store.Report(ctx, name, ctx.Value(reportKey{}).(database.ReportOptions))
			}
			if err != nil {
				databaseError(w, err)
				return
			}
			writeJSON(w, 200, result)
		}
	}
	for name := range reportSpecs {
		r.With(validateReport(name), a.RequireUser, RequireAdmin).Get("/api/v1/reports/"+name, handler(name))
	}
	r.With(validateReport(""), a.RequireUser, RequireAdmin).Post("/api/v1/admin/maintenance/revenue/refresh", handler(""))
}
