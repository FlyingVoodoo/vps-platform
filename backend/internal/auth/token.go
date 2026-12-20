package auth

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const TokenLifetime = time.Hour

// Integer pointers reject fractional/string dates and distinguish absent claims.
type claims struct {
	Subject   string `json:"sub"`
	Role      string `json:"role"`
	IssuedAt  *int64 `json:"iat"`
	ExpiresAt *int64 `json:"exp"`
}

func (c *claims) UnmarshalJSON(data []byte) error {
	// JWT claim names are case-sensitive; struct decoding alone is not.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name, dst := range map[string]any{
		"sub": &c.Subject, "role": &c.Role, "iat": &c.IssuedAt, "exp": &c.ExpiresAt,
	} {
		raw, ok := fields[name]
		if !ok {
			return ErrUnauthorized
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return err
		}
	}
	return nil
}

func (c claims) GetExpirationTime() (*jwt.NumericDate, error) { return numericDate(c.ExpiresAt), nil }
func (c claims) GetIssuedAt() (*jwt.NumericDate, error)       { return numericDate(c.IssuedAt), nil }
func (c claims) GetNotBefore() (*jwt.NumericDate, error)      { return nil, nil }
func (c claims) GetIssuer() (string, error)                   { return "", nil }
func (c claims) GetSubject() (string, error)                  { return c.Subject, nil }
func (c claims) GetAudience() (jwt.ClaimStrings, error)       { return nil, nil }
func numericDate(n *int64) *jwt.NumericDate {
	if n == nil {
		return nil
	}
	return jwt.NewNumericDate(time.Unix(*n, 0))
}
func (c claims) Validate() error {
	id, err := strconv.ParseInt(c.Subject, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != c.Subject ||
		(c.Role != "user" && c.Role != "admin") || c.IssuedAt == nil || c.ExpiresAt == nil ||
		*c.IssuedAt < 0 || *c.ExpiresAt < 3600 || *c.ExpiresAt-3600 != *c.IssuedAt {
		return ErrUnauthorized
	}
	return nil
}

type Tokens struct {
	key []byte
	now func() time.Time
}

func NewTokens(secret string, now func() time.Time) (*Tokens, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT secret must contain at least 32 bytes")
	}
	if now == nil {
		now = time.Now
	}
	return &Tokens{key: []byte(secret), now: now}, nil
}

type LoginResult struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresIn   int       `json:"expires_in"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func (t *Tokens) Issue(user User) (LoginResult, error) {
	iat := t.now().UTC().Unix()
	exp := iat + int64(TokenLifetime/time.Second)
	c := claims{Subject: strconv.FormatInt(user.ID, 10), Role: user.Role, IssuedAt: &iat, ExpiresAt: &exp}
	if err := c.Validate(); err != nil {
		return LoginResult{}, err
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(t.key)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{AccessToken: token, TokenType: "Bearer", ExpiresIn: 3600, ExpiresAt: time.Unix(exp, 0).UTC()}, nil
}

func (t *Tokens) Verify(raw string) (User, error) {
	if len(raw) == 0 || len(raw) > 8192 {
		return User{}, ErrUnauthorized
	}
	c := new(claims)
	token, err := jwt.ParseWithClaims(raw, c, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodHS256 {
			return nil, ErrUnauthorized
		}
		return t.key, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(t.now))
	if err != nil || !token.Valid {
		return User{}, ErrUnauthorized
	}
	id, _ := strconv.ParseInt(c.Subject, 10, 64)
	return User{ID: id, Role: c.Role}, nil
}
