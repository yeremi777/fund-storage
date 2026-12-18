package auth

import (
	"errors"
	"fmt"
	"time"
)

const (
	RoleAdmin  = "admin"
	RoleMember = "member"

	StatusPending  = "pending"
	StatusActive   = "active"
	StatusInactive = "inactive"
)

var (
	ErrUsernameTaken  = errors.New("username is already registered")
	ErrNotFound       = errors.New("not found")
	ErrNotPending     = errors.New("registration is not pending")
	ErrNotApproved    = errors.New("registration is not approved")
	ErrInactive       = errors.New("user is inactive")
	ErrAfterDeparture = errors.New("joining month is after the month the first active period closed")
)

type User struct {
	ID           string
	Username     string
	Name         string
	Role         string
	Status       string
	JoinedPeriod *string
}

type NewUser struct {
	Username     string
	PasswordHash string
	Name         string
}

type Credential struct {
	User         User
	PasswordHash string
}

type Attempt struct {
	ID        int64
	Remaining int
}

type LockedError struct{ RetryAfter time.Duration }

func (e *LockedError) Error() string {
	return fmt.Sprintf("sign-in is locked for %s", e.RetryAfter)
}
