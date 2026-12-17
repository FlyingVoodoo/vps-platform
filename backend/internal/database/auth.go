package database

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type AuthStore struct{ DB Queryer }

func (s AuthStore) UserByEmail(ctx context.Context, email string) (auth.User, error) {
	var u auth.User
	err := s.DB.QueryRow(ctx, `SELECT id, role, password_hash, disabled_at FROM public.users WHERE email = $1`, email).
		Scan(&u.ID, &u.Role, &u.PasswordHash, &u.DisabledAt)
	return u, classify(err)
}

func (s AuthStore) UserByID(ctx context.Context, id int64) (auth.User, error) {
	var u auth.User
	err := s.DB.QueryRow(ctx, `SELECT id, role, disabled_at FROM public.users WHERE id = $1`, id).
		Scan(&u.ID, &u.Role, &u.DisabledAt)
	return u, classify(err)
}

func (s AuthStore) OwnsInstance(ctx context.Context, userID, instanceID int64) (bool, error) {
	var owned bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.instances WHERE id = $1 AND user_id = $2)`, instanceID, userID).Scan(&owned)
	return owned, classify(err)
}

func classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrNotFound
	}
	var pgErr *pgconn.PgError
	var netErr net.Error
	var connectErr *pgconn.ConnectError
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.As(err, &netErr) || errors.As(err, &connectErr) ||
		(errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "08") || pgErr.Code == "57P01" || pgErr.Code == "57P02" || pgErr.Code == "57P03" || pgErr.Code == "53300")) {
		return auth.ErrUnavailable
	}
	return errors.New("internal database error")
}
