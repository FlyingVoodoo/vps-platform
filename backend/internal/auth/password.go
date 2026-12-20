package auth

import (
	"errors"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// ValidPassword preserves the exact password bytes, including whitespace.
func ValidPassword(password string, creating bool) bool {
	min := 1
	if creating {
		min = 12
	}
	return utf8.ValidString(password) && len(password) <= 72 && utf8.RuneCountInString(password) >= min
}

// HashPassword is shared with administrative user creation/password changes.
func HashPassword(password string) (string, error) {
	if !ValidPassword(password, true) {
		return "", errors.New("invalid password length")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func CheckPassword(hash, password string) bool {
	return ValidPassword(password, false) && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
