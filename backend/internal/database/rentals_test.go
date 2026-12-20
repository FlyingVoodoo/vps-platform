package database

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRentalSQLStates(t *testing.T) {
	for code, want := range map[string]error{
		"P1001": ErrInvalid, "P1002": auth.ErrNotFound, "P1003": auth.ErrDisabled, "P1004": ErrForbidden,
		"P1005": Conflict("catalog_disabled"), "P1006": Conflict("price_unavailable"),
		"P1007": Conflict("insufficient_funds"), "P1008": Conflict("insufficient_resources"),
		"P1009": Conflict("rental_not_active"), "P1010": Conflict("rental_expired"),
		"P1011": Conflict("idempotency_conflict"), "P1012": Conflict("amount_overflow"),
	} {
		err := writeFailure(&pgconn.PgError{Code: code, Message: "private detail"})
		if !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", code, err, want)
		}
	}
}

type commitDB struct {
	Queryer
	attempts int
	failure  error
}

type commitTx struct {
	pgx.Tx
	failure error
}

func (db *commitDB) Begin(context.Context) (pgx.Tx, error) {
	db.attempts++
	tx := &commitTx{failure: db.failure}
	db.failure = nil
	return tx, nil
}
func (tx *commitTx) Commit(context.Context) error   { return tx.failure }
func (tx *commitTx) Rollback(context.Context) error { return nil }

func TestWriteCommitFailure(t *testing.T) {
	for _, tc := range []struct {
		failure  error
		want     error
		attempts int
	}{
		{&pgconn.PgError{Code: "40001"}, nil, 2},
		{&pgconn.PgError{Code: "40P01"}, nil, 2},
		{io.ErrUnexpectedEOF, auth.ErrUnavailable, 1},
		{&pgconn.PgError{Code: "P1011"}, Conflict("idempotency_conflict"), 1},
	} {
		db := &commitDB{failure: tc.failure}
		result, err := runWrite(context.Background(), db, func(tx pgx.Tx) (json.RawMessage, error) {
			if db.attempts == 1 {
				return json.RawMessage(`{"uncommitted":true}`), nil
			}
			return json.RawMessage(`{"ok":true}`), nil
		})
		if db.attempts != tc.attempts || !errors.Is(err, tc.want) || err != nil && result != nil || err == nil && string(result) != `{"ok":true}` {
			t.Errorf("%v: attempts=%d result=%s err=%v", tc.failure, db.attempts, result, err)
		}
	}
}
