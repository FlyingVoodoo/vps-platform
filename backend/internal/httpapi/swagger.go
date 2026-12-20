package httpapi

import (
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	swaggerFiles "github.com/swaggo/files/v2"
)

const swaggerPage = `<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><title>VPS API — Swagger UI</title>
<link rel="stylesheet" href="/swagger/swagger-ui.css"></head>
<body><div id="swagger-ui"></div><script src="/swagger/swagger-ui-bundle.js"></script>
<script>
SwaggerUIBundle({
  url: "/openapi.yaml", dom_id: "#swagger-ui", validatorUrl: null,
  requestInterceptor: req => {
    const url = new URL(req.url, location.origin);
    req.url = location.origin + url.pathname + url.search;
    return req;
  }
});
</script></body></html>`

func registerSwagger(r chi.Router) {
	for _, path := range []string{"/swagger", "/swagger/", "/swagger/index.html"} {
		r.Get(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(swaggerPage))
		})
	}
	for _, file := range []string{"swagger-ui.css", "swagger-ui-bundle.js"} {
		r.Get("/swagger/"+file, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, swaggerFiles.FS, file)
		})
	}
	// Working directory is backend for go run and / in the Compose image.
	spec := "../docs/openapi.yaml"
	if _, err := os.Stat("docs/openapi.yaml"); err == nil {
		spec = "docs/openapi.yaml"
	}
	r.Get("/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		http.ServeFile(w, r, spec)
	})
}
