package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestTokens(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	tokens, err := NewTokens(strings.Repeat("s", 32), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	result, err := tokens.Issue(User{ID: 42, Role: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if result.TokenType != "Bearer" || result.ExpiresIn != 3600 || !result.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("result=%+v", result)
	}
	u, err := tokens.Verify(result.AccessToken)
	if err != nil || u.ID != 42 || u.Role != "user" {
		t.Fatalf("user=%+v err=%v", u, err)
	}
	now = now.Add(time.Hour - time.Nanosecond)
	if _, err := tokens.Verify(result.AccessToken); err != nil {
		t.Fatal("expired before exp", err)
	}
	now = now.Add(time.Nanosecond)
	if _, err := tokens.Verify(result.AccessToken); err == nil {
		t.Fatal("accepted at exp")
	}
	if _, err := NewTokens("short", nil); err == nil {
		t.Fatal("short secret")
	}
}

func TestInvalidTokens(t *testing.T) {
	now := time.Unix(1768478400, 0).UTC()
	secret := strings.Repeat("s", 32)
	tokens, _ := NewTokens(secret, func() time.Time { return now })
	for _, tc := range []struct {
		name   string
		mutate func(jwt.MapClaims)
		method jwt.SigningMethod
		key    any
	}{
		{"no sub", func(c jwt.MapClaims) { delete(c, "sub") }, nil, nil},
		{"uppercase sub", func(c jwt.MapClaims) { c["SUB"] = c["sub"]; delete(c, "sub") }, nil, nil},
		{"uppercase exp", func(c jwt.MapClaims) { c["EXP"] = c["exp"]; delete(c, "exp") }, nil, nil},
		{"numeric sub", func(c jwt.MapClaims) { c["sub"] = 1 }, nil, nil},
		{"negative sub", func(c jwt.MapClaims) { c["sub"] = "-1" }, nil, nil},
		{"zero sub", func(c jwt.MapClaims) { c["sub"] = "0" }, nil, nil},
		{"overflow sub", func(c jwt.MapClaims) { c["sub"] = "9223372036854775808" }, nil, nil},
		{"role", func(c jwt.MapClaims) { c["role"] = "owner" }, nil, nil},
		{"no role", func(c jwt.MapClaims) { delete(c, "role") }, nil, nil},
		{"no iat", func(c jwt.MapClaims) { delete(c, "iat") }, nil, nil},
		{"null iat", func(c jwt.MapClaims) { c["iat"] = nil }, nil, nil},
		{"no exp", func(c jwt.MapClaims) { delete(c, "exp") }, nil, nil},
		{"string exp", func(c jwt.MapClaims) { c["exp"] = "1768482000" }, nil, nil},
		{"fraction iat", func(c jwt.MapClaims) { c["iat"] = float64(now.Unix()) + .5 }, nil, nil},
		{"future iat", func(c jwt.MapClaims) { c["iat"] = now.Unix() + 1; c["exp"] = now.Unix() + 3601 }, nil, nil},
		{"wrong lifetime", func(c jwt.MapClaims) { c["exp"] = now.Unix() + 7200 }, nil, nil},
		{"wrong key", nil, nil, []byte(strings.Repeat("x", 32))},
		{"HS384", nil, jwt.SigningMethodHS384, nil},
		{"none", nil, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := jwt.MapClaims{"sub": "42", "role": "user", "iat": now.Unix(), "exp": now.Unix() + 3600}
			if tc.mutate != nil {
				tc.mutate(c)
			}
			method, key := tc.method, tc.key
			if method == nil {
				method = jwt.SigningMethodHS256
			}
			if key == nil {
				key = []byte(secret)
			}
			raw, err := jwt.NewWithClaims(method, c).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tokens.Verify(raw); err == nil {
				t.Fatal("accepted invalid token")
			}
		})
	}
	for _, raw := range []string{"", "abc", "a.b.c", strings.Repeat("a", 8193)} {
		if _, err := tokens.Verify(raw); err == nil {
			t.Fatal("accepted malformed token")
		}
	}
}
