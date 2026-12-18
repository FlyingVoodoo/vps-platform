package database

import (
	"context"
	"errors"
	"testing"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type failingBegin struct {
	Queryer
	code     string
	attempts int
}

func (db *failingBegin) Begin(context.Context) (pgx.Tx, error) {
	db.attempts++
	return nil, &pgconn.PgError{Code: db.code, Message: "private detail"}
}

func TestCatalogRetries(t *testing.T) {
	for _, code := range []string{"40001", "40P01", "23505", "08006"} {
		db := &failingBegin{code: code}
		_, err := (Catalog{DB: db}).Write(context.Background(), 1, "regions", 1, Changes{}, true)
		switch code {
		case "40001", "40P01":
			if db.attempts != 3 || !errors.Is(err, ErrRetry) {
				t.Fatalf("%s attempts=%d err=%v", code, db.attempts, err)
			}
		case "08006":
			if db.attempts != 1 || !errors.Is(err, auth.ErrUnavailable) {
				t.Fatal(err)
			}
		default:
			var conflict Conflict
			if db.attempts != 1 || err == nil || errors.As(err, &conflict) || err.Error() != "internal database error" {
				t.Fatal(err)
			}
		}
	}
}
