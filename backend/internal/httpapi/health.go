package httpapi

import (
	"context"
	"net/http"
	"time"
)

type Pinger interface{ Ping(context.Context) error }

func health(w http.ResponseWriter, r *http.Request) {
	if !noInput(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func readiness(db Pinger, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !noInput(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			writeError(w, 503, "database_unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}
