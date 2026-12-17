package auth

import (
	"strings"
	"testing"
)

func TestPasswordHash(t *testing.T) {
	password := "  Synthetic-password-42!  "
	a, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	b, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if a == b || a == password || !CheckPassword(a, password) || CheckPassword(a, strings.TrimSpace(password)) || CheckPassword(a, "wrong") || CheckPassword("broken-hash", password) {
		t.Fatal("hash/verification invariant failed")
	}
}

func TestPasswordLengths(t *testing.T) {
	for _, tc := range []struct {
		password      string
		create, login bool
	}{
		{"", false, false}, {"a", false, true}, {strings.Repeat("a", 11), false, true},
		{strings.Repeat("a", 12), true, true}, {strings.Repeat("a", 72), true, true}, {strings.Repeat("a", 73), false, false},
		{strings.Repeat("я", 36), true, true}, {strings.Repeat("я", 37), false, false}, {string([]byte{0xff}), false, false},
	} {
		if ValidPassword(tc.password, true) != tc.create || ValidPassword(tc.password, false) != tc.login {
			t.Fatalf("length=%d", len(tc.password))
		}
		if !tc.create {
			if _, err := HashPassword(tc.password); err == nil {
				t.Fatal("invalid creation password accepted")
			}
		}
	}
}
