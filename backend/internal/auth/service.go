package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrNotFound           = errors.New("not_found")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrInvalidCredentials = errors.New("invalid_credentials")
	ErrDisabled           = errors.New("user_disabled")
	ErrUnavailable        = errors.New("database_unavailable")
)

type User struct {
	ID           int64
	Role         string
	PasswordHash string
	DisabledAt   *time.Time
}

type Store interface {
	UserByEmail(context.Context, string) (User, error)
	UserByID(context.Context, int64) (User, error)
	OwnsInstance(context.Context, int64, int64) (bool, error)
}

type Service struct {
	store     Store
	tokens    *Tokens
	dummyHash string
}

func NewService(store Store, tokens *Tokens) (*Service, error) {
	// An unknown email still performs bcrypt work at the standard cost.
	hash, err := bcrypt.GenerateFromPassword([]byte("synthetic-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, tokens: tokens, dummyHash: string(hash)}, nil
}

func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

func (s *Service) Login(ctx context.Context, email, password string) (LoginResult, error) {
	u, err := s.store.UserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(err, ErrNotFound) {
		CheckPassword(s.dummyHash, password)
		return LoginResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return LoginResult{}, err
	}
	if !CheckPassword(u.PasswordHash, password) {
		return LoginResult{}, ErrInvalidCredentials
	}
	if u.DisabledAt != nil {
		return LoginResult{}, ErrDisabled
	}
	return s.tokens.Issue(u)
}

func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	claims, err := s.tokens.Verify(token)
	if err != nil {
		return User{}, ErrUnauthorized
	}
	u, err := s.store.UserByID(ctx, claims.ID)
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	if u.DisabledAt != nil {
		return User{}, ErrDisabled
	}
	if u.Role != claims.Role {
		return User{}, ErrUnauthorized
	}
	// Never propagate the password hash into request contexts.
	u.PasswordHash = ""
	return u, nil
}

func (s *Service) CheckOwnership(ctx context.Context, userID, instanceID int64) error {
	owned, err := s.store.OwnsInstance(ctx, userID, instanceID)
	if err != nil {
		return err
	}
	if !owned {
		return ErrNotFound
	}
	return nil
}
