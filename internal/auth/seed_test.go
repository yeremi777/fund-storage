package auth

import (
	"strings"
	"testing"
)

func TestNewAdmin(t *testing.T) {
	user, err := NewAdmin("  Admin ", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "admin" || user.Name != "Admin" || !verifyPassword(user.PasswordHash, "correct horse") {
		t.Fatalf("user = %+v", user)
	}
	for name, tc := range map[string]struct{ username, password string }{
		"empty username": {"", "correct horse"},
		"bad username":   {"ad min", "correct horse"},
		"short password": {"admin", "short"},
		"empty password": {"admin", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewAdmin(tc.username, tc.password)
			if err == nil || (tc.password != "" && strings.Contains(err.Error(), tc.password)) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
