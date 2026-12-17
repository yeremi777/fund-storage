package auth

import (
	"errors"
	"fmt"
)

func NewAdmin(username, password string) (NewUser, error) {
	username = normalizeUsername(username)
	if !usernamePattern.MatchString(username) {
		return NewUser{}, errors.New("ADMIN_USERNAME must be 3 to 30 characters of a-z, 0-9, underscore or dot")
	}
	if !validPassword(password) {
		return NewUser{}, errors.New("ADMIN_PASSWORD must be 8 to 128 characters")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return NewUser{}, fmt.Errorf("hash admin password: %w", err)
	}
	return NewUser{Username: username, PasswordHash: hash, Name: "Admin"}, nil
}
