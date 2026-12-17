package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestPasswordHash(t *testing.T) {
	first, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	second, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("hashes of one password share a salt")
	}
	if !strings.HasPrefix(first, "pbkdf2-sha256$600000$") || strings.Contains(first, "correct horse") {
		t.Fatalf("hash = %s", first)
	}
	parts := strings.Split(first, "$")
	if salt, err := b64.DecodeString(parts[2]); err != nil || len(salt) != 16 {
		t.Fatalf("salt = %d bytes, error = %v", len(salt), err)
	}
	if key, err := b64.DecodeString(parts[3]); err != nil || len(key) != 32 {
		t.Fatalf("key = %d bytes, error = %v", len(key), err)
	}
	if !verifyPassword(first, "correct horse") || verifyPassword(first, "correct horsf") {
		t.Fatal("password verification is wrong")
	}
	for _, malformed := range []string{"", "plain", "pbkdf2-sha256$x$a$b", "pbkdf2-sha256$0$AAAA$AAAA", "bcrypt$600000$AAAA$AAAA", "pbkdf2-sha256$600000$!!$AAAA"} {
		if verifyPassword(malformed, "correct horse") {
			t.Fatalf("malformed hash %q verified", malformed)
		}
	}
}

func TestToken(t *testing.T) {
	secret := bytes.Repeat([]byte("s"), 32)
	now := time.Unix(1_800_000_000, 0)
	token, err := signToken(secret, "user-1", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if subject, err := parseToken(secret, token, now); err != nil || subject != "user-1" {
		t.Fatalf("subject = %q, error = %v", subject, err)
	}
	if _, err := parseToken(secret, token, now.Add(time.Hour)); err == nil {
		t.Fatal("token was accepted at its expiry")
	}
	if _, err := parseToken(bytes.Repeat([]byte("t"), 32), token, now); err == nil {
		t.Fatal("token signed with another secret was accepted")
	}
	parts := strings.Split(token, ".")
	enc := base64.RawURLEncoding
	tamperedPayload := parts[0] + "." + enc.EncodeToString([]byte(`{"sub":"user-2","iat":1,"exp":9999999999}`)) + "." + parts[2]
	noneHeader := enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + parts[1] + "."
	hs512 := enc.EncodeToString([]byte(`{"alg":"HS512","typ":"JWT"}`)) + "." + parts[1] + "." + parts[2]
	for name, bad := range map[string]string{"empty": "", "two parts": parts[0] + "." + parts[1], "tampered payload": tamperedPayload, "alg none": noneHeader, "other alg": hs512, "bad signature": parts[0] + "." + parts[1] + ".AAAA"} {
		if _, err := parseToken(secret, bad, now); err == nil {
			t.Fatalf("%s token was accepted", name)
		}
	}
}

func TestNewSession(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 123456789, time.UTC)
	first, err := newSession(now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := newSession(now)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(first.identifier))
	if len(first.identifier) != 64 || first.identifier == second.identifier || !bytes.Equal(first.digest, want[:]) {
		t.Fatalf("session = %+v", first)
	}
	if !first.expiresAt.Equal(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("expires at %v", first.expiresAt)
	}
}
