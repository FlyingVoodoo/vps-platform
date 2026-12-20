package httpapi

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

var codePattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,31}$")

func timestamp(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !strings.HasSuffix(s, "Z") || strings.Contains(s, ",") || len(s) < 20 || s[13] != ':' || t.Year() == 0 {
		return nil
	}
	t = t.Truncate(time.Microsecond)
	return &t
}

func number(s string) (int64, bool) {
	n, err := strconv.ParseUint(s, 10, 63)
	return int64(n), err == nil
}

func parseList(resource, raw string) (database.ListOptions, bool) {
	q := database.ListOptions{Limit: 20, Sort: "id"}
	if resource == "transactions" || resource == "invoices" {
		q.Sort = "-created_at"
	}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return q, false
	}
	for key, values := range params {
		if len(values) != 1 {
			return q, false
		}
		value := values[0]
		switch key {
		case "limit", "offset", "plan_id", "region_id":
			n, ok := number(value)
			if !ok || n == 0 && key != "offset" {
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
			case "plan_id":
				if resource != "prices" && resource != "instances" {
					return q, false
				}
				q.PlanID = &n
			case "region_id":
				if resource != "nodes" && resource != "instances" {
					return q, false
				}
				q.RegionID = &n
			}
		case "status":
			if resource != "instances" || (value != "active" && value != "terminated") {
				return q, false
			}
			q.Status = value
		case "kind":
			if resource != "transactions" || (value != "charge" && value != "topup") {
				return q, false
			}
			q.Kind = value
		case "sort":
			if !database.ValidSort(resource, value) {
				return q, false
			}
			q.Sort = value
		case "role":
			if resource != "users" || !validRole(value) {
				return q, false
			}
			q.Role = value
		case "enabled", "disabled":
			if value != "true" && value != "false" {
				return q, false
			}
			b := value == "true"
			if key == "disabled" && resource == "users" {
				q.Disabled = &b
			} else if key == "enabled" && (resource == "regions" || resource == "nodes" || resource == "plans") {
				q.Enabled = &b
			} else {
				return q, false
			}
		case "as_of":
			q.AsOf = timestamp(value)
			if resource != "prices" || q.AsOf == nil {
				return q, false
			}
		default:
			return q, false
		}
	}
	return q, true
}

func validRole(role string) bool { return role == "admin" || role == "user" }

type bodySchema struct{ required, optional, patch string }

var schemas = map[string]bodySchema{
	"users":   {"email password role", "", "email password role disabled"},
	"regions": {"code name", "enabled", "name enabled"},
	"nodes":   {"region_id name total_cpu total_ram_mib total_disk_mib", "enabled", "name enabled total_cpu total_ram_mib total_disk_mib"},
	"plans":   {"code cpu ram_mib disk_mib", "enabled", "cpu ram_mib disk_mib enabled"},
	"prices":  {"plan_id daily_price_minor valid_from", "valid_to", "daily_price_minor valid_from valid_to"},
}

type catalogBody struct {
	database.Changes
	password string
}

func (b *catalogBody) parse(resource string, create bool, fields map[string]json.RawMessage) bool {
	schema := schemas[resource]
	allowed := strings.Fields(schema.patch)
	if create {
		for _, key := range strings.Fields(schema.required) {
			if fields[key] == nil {
				return false
			}
		}
		allowed = strings.Fields(schema.required + " " + schema.optional)
	}
	for key, raw := range fields {
		if !slices.Contains(allowed, key) || !b.field(key, raw) {
			return false
		}
	}
	return len(fields) > 0 && (b.ValidFrom == nil || b.ValidTo == nil || b.ValidTo.After(*b.ValidFrom))
}

func (b *catalogBody) field(key string, raw json.RawMessage) bool {
	if string(raw) == "null" {
		b.ValidToSet = key == "valid_to"
		return b.ValidToSet
	}
	var s string
	switch key {
	case "enabled":
		return json.Unmarshal(raw, &b.Enabled) == nil
	case "disabled":
		return json.Unmarshal(raw, &b.Disabled) == nil
	case "region_id":
		return json.Unmarshal(raw, &b.RegionID) == nil && *b.RegionID > 0
	case "plan_id":
		return json.Unmarshal(raw, &b.PlanID) == nil && *b.PlanID > 0
	case "daily_price_minor":
		return json.Unmarshal(raw, &b.DailyPrice) == nil && *b.DailyPrice > 0
	case "cpu", "total_cpu":
		return json.Unmarshal(raw, &b.CPU) == nil && *b.CPU > 0
	case "ram_mib", "total_ram_mib":
		return json.Unmarshal(raw, &b.RAM) == nil && *b.RAM > 0
	case "disk_mib", "total_disk_mib":
		return json.Unmarshal(raw, &b.Disk) == nil && *b.Disk > 0
	}
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	switch key {
	case "email":
		s = auth.NormalizeEmail(s)
		b.Email = &s
		return validEmail(s)
	case "password":
		b.password = s
		return auth.ValidPassword(s, true)
	case "role":
		b.Role = &s
		return validRole(s)
	case "code":
		b.Code = &s
		return codePattern.MatchString(s)
	case "name":
		b.Name = &s
		return strings.TrimSpace(s) != "" && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= 100
	case "valid_from":
		b.ValidFrom = timestamp(s)
		return b.ValidFrom != nil
	case "valid_to":
		b.ValidToSet = true
		b.ValidTo = timestamp(s)
		return b.ValidTo != nil
	}
	return false
}
