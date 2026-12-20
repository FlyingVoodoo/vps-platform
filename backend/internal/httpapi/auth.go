package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/go-chi/chi/v5"
)

type Auth struct {
	Service *auth.Service
	Timeout time.Duration
}
type userKey struct{}

func CurrentUser(ctx context.Context) (auth.User, bool) {
	u, ok := ctx.Value(userKey{}).(auth.User)
	return u, ok
}

func authError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, 401, "invalid_credentials")
	case errors.Is(err, auth.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, 401, "unauthorized")
	case errors.Is(err, auth.ErrDisabled):
		writeError(w, 403, "user_disabled")
	case errors.Is(err, auth.ErrNotFound):
		writeError(w, 404, "not_found")
	case errors.Is(err, auth.ErrUnavailable):
		writeError(w, 503, "database_unavailable")
	default:
		writeError(w, 500, "internal_error")
	}
}

func (a Auth) Login(w http.ResponseWriter, r *http.Request) {
	// RawMessage keys enforce exact field names (encoding/json structs accept
	// case-insensitive matches), and reject null for required strings.
	var fields map[string]json.RawMessage
	if !decodeJSON(w, r, &fields) {
		return
	}
	var email, password *string
	if len(fields) != 2 || json.Unmarshal(fields["email"], &email) != nil ||
		json.Unmarshal(fields["password"], &password) != nil || email == nil || password == nil {
		writeError(w, 400, "validation_error")
		return
	}
	normalized := auth.NormalizeEmail(*email)
	if !validEmail(normalized) || !auth.ValidPassword(*password, false) {
		writeError(w, 400, "validation_error")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.Timeout)
	defer cancel()
	result, err := a.Service.Login(ctx, normalized, *password)
	if err != nil {
		authError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}

func (a Auth) RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values("Authorization")
		if len(values) != 1 {
			authError(w, auth.ErrUnauthorized)
			return
		}
		parts := strings.Fields(values[0])
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			authError(w, auth.ErrUnauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), a.Timeout)
		u, err := a.Service.Authenticate(ctx, parts[1])
		cancel()
		if err != nil {
			authError(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	})
}

func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := CurrentUser(r.Context())
		if !ok {
			authError(w, auth.ErrUnauthorized)
			return
		}
		if u.Role != "admin" {
			writeError(w, 403, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ValidateInstanceID belongs before RequireUser to preserve syntax error priority.
func ValidateInstanceID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= 0 || strings.IndexFunc(id, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
			writeError(w, 400, "validation_error")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireInstanceOwner is for /instances/{id} and nested invoice/action routes.
// SQL business operations must recheck ownership within their own transaction.
func (a Auth) RequireInstanceOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := CurrentUser(r.Context())
		if !ok {
			authError(w, auth.ErrUnauthorized)
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, 400, "validation_error")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), a.Timeout)
		defer cancel()
		if err := a.Service.CheckOwnership(ctx, u.ID, id); err != nil {
			authError(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validEmail(normalized string) bool {
	address, err := mail.ParseAddress(normalized)
	return err == nil && address.Address == normalized && utf8.ValidString(normalized) &&
		utf8.RuneCountInString(normalized) <= 254 && strings.IndexFunc(normalized, unicode.IsSpace) < 0
}
