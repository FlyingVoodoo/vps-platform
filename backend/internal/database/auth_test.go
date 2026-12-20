package database

import (
	"context"
	"errors"
	"testing"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestClassify(t *testing.T) {
	for _, tc := range []struct{ err, want error }{
		{nil, nil}, {pgx.ErrNoRows, auth.ErrNotFound}, {context.DeadlineExceeded, auth.ErrUnavailable},
		{context.Canceled, auth.ErrUnavailable}, {&pgconn.PgError{Code: "08006", Message: "private"}, auth.ErrUnavailable},
		{&pgconn.PgError{Code: "57P01"}, auth.ErrUnavailable}, {&pgconn.PgError{Code: "53300"}, auth.ErrUnavailable},
	} {
		if got := classify(tc.err); !errors.Is(got, tc.want) {
			t.Fatalf("got=%v want=%v", got, tc.want)
		}
	}
	for _, err := range []error{&pgconn.PgError{Code: "42P01", Message: "private table"}, errors.New("secret SQL")} {
		if got := classify(err); got == nil || got.Error() != "internal database error" {
			t.Fatalf("unsafe error: %v", got)
		}
	}
}
