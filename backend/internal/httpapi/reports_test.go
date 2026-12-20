package httpapi

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
)

func TestReportGuards(t *testing.T) {
	a, s, tokens := authFixture(t)
	router := NewRouter(nil, a, time.Second, database.Catalog{})
	token, err := tokens.Issue(s.user)
	if err != nil {
		t.Fatal(err)
	}
	const period = "from=2025-01-01T00:00:00Z&to=2025-02-01T00:00:00Z"
	for _, path := range []string{
		"revenue", "revenue?from=2025-01-01T00:00:00Z", "user-spend?from=2025-01-01T00:00:00Z&to=2025-01-01T00:00:00Z",
		"popular-plans?from=2025-01-01T00:00:00%2B00:00&to=2025-02-01T00:00:00Z",
		"revenue?" + period + "&min_sales=-1", "revenue?" + period + "&sort=id", "price-history?" + period + "&region_id=1",
		"active-rentals?" + period, "active-rentals?user_id=0", "active-rentals?region_id=9223372036854775808",
		"utilization?enabled=1", "utilization?limit=0", "utilization?limit=101", "utilization?offset=-1",
		"inactive-users?sort=-id%20desc", "inactive-users?disabled=false&disabled=false", "inactive-users?unknown=x",
	} {
		assertCode(t, catalogCall(router, "", "GET", "reports/"+path, ""), 400, "validation_error")
	}
	assertCode(t, catalogCall(router, "", "GET", "reports/missing", ""), 404, "not_found")
	assertCode(t, catalogCall(router, "", "POST", refreshPath+"?view=other", ""), 400, "validation_error")
	check := func(method, path string) {
		t.Helper()
		assertCode(t, catalogCall(router, "", method, path, "{}"), 400, "validation_error")
		assertCode(t, catalogCall(router, "", method, path, ""), 401, "unauthorized")
		assertCode(t, catalogCall(router, token.AccessToken, method, path, ""), 403, "forbidden")
	}
	for name, spec := range reportSpecs {
		path := "reports/" + name
		if spec.period {
			path += "?" + period
		}
		check("GET", path)
	}
	check("POST", refreshPath)
}

func TestSwagger(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	router := NewRouter(nil, Auth{}, time.Second, database.Catalog{})
	for path, match := range map[string]string{
		"/swagger/": "SwaggerUIBundle(", "/swagger/index.html": "/openapi.yaml",
		"/swagger/swagger-ui.css": ".swagger-ui", "/swagger/swagger-ui-bundle.js": "SwaggerUIBundle",
		"/openapi.yaml": "/api/v1/" + refreshPath,
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), match) {
			t.Errorf("%s status %d, expected %q", path, w.Code, match)
		}
	}
}
