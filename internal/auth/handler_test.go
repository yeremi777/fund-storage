package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/httpx"
)

var (
	testNow    = time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	testSecret = bytes.Repeat([]byte("s"), 32)
	testHash   = sync.OnceValue(func() string {
		hash, err := hashPassword("correct horse")
		if err != nil {
			panic(err)
		}
		return hash
	})
)

type fakeUser struct {
	User
	hash string
}

type fakeSession struct {
	userID  string
	expires time.Time
	revoked bool
}

type reservation struct {
	username string
	ipHash   []byte
}

type fakeStore struct {
	users               map[string]*fakeUser
	sessions            map[string]*fakeSession
	order               []string
	locked              *LockedError
	remaining           int
	reserved            []reservation
	confirmed           []int64
	credentials         int
	hashLookups         int
	actors              []string
	firstDepartureMonth string
	deactivateOnLogin   string
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: map[string]*fakeUser{}, sessions: map[string]*fakeSession{}}
}

func (f *fakeStore) add(username, role, status string) *fakeUser {
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", len(f.users)+1)
	u := &fakeUser{User: User{ID: id, Username: username, Name: strings.ToUpper(username[:1]) + username[1:], Role: role, Status: status}, hash: testHash()}
	if status == StatusActive && role == RoleMember {
		period := "2026-12"
		u.JoinedPeriod = &period
	}
	f.users[username] = u
	f.order = append(f.order, username)
	return u
}

func (f *fakeStore) byID(id string) *fakeUser {
	for _, u := range f.users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (f *fakeStore) CreatePending(_ context.Context, n NewUser) (User, error) {
	if _, ok := f.users[n.Username]; ok {
		return User{}, ErrUsernameTaken
	}
	u := f.add(n.Username, RoleMember, StatusPending)
	u.Name, u.hash = n.Name, n.PasswordHash
	return u.User, nil
}

func (f *fakeStore) ReserveAttempt(_ context.Context, username string, ipHash []byte) (Attempt, error) {
	if f.locked != nil {
		return Attempt{}, f.locked
	}
	f.reserved = append(f.reserved, reservation{username, ipHash})
	return Attempt{ID: int64(len(f.reserved)), Remaining: f.remaining}, nil
}

func (f *fakeStore) ConfirmAttempt(_ context.Context, id int64) error {
	f.confirmed = append(f.confirmed, id)
	return nil
}

func (f *fakeStore) Credentials(_ context.Context, username string) (Credential, error) {
	f.credentials++
	u, ok := f.users[username]
	if !ok {
		return Credential{}, ErrNotFound
	}
	credential := Credential{User: u.User, PasswordHash: u.hash}
	if f.deactivateOnLogin == username {
		u.Status = StatusInactive
	}
	return credential, nil
}

func (f *fakeStore) CreateSession(_ context.Context, userID string, digest []byte, expiresAt time.Time) error {
	if u := f.byID(userID); u != nil && u.Status != StatusActive {
		return ErrInactive
	}
	f.sessions[hex.EncodeToString(digest)] = &fakeSession{userID: userID, expires: expiresAt}
	return nil
}

func (f *fakeStore) SessionUser(_ context.Context, userID string, digest []byte) (User, error) {
	s, ok := f.sessions[hex.EncodeToString(digest)]
	u := f.byID(userID)
	if !ok || u == nil || s.revoked || s.userID != userID || !s.expires.After(testNow) || u.Status != StatusActive {
		return User{}, ErrNotFound
	}
	return u.User, nil
}

func (f *fakeStore) RevokeSession(_ context.Context, userID string, digest []byte) error {
	if s, ok := f.sessions[hex.EncodeToString(digest)]; ok && s.userID == userID {
		s.revoked = true
	}
	return nil
}

func (f *fakeStore) PasswordHash(_ context.Context, userID string) (string, error) {
	f.hashLookups++
	if u := f.byID(userID); u != nil {
		return u.hash, nil
	}
	return "", ErrNotFound
}

func (f *fakeStore) ChangePassword(_ context.Context, userID string, keep []byte, hash string) error {
	f.byID(userID).hash = hash
	for key, s := range f.sessions {
		if s.userID == userID && key != hex.EncodeToString(keep) {
			s.revoked = true
		}
	}
	return nil
}

func (f *fakeStore) Pending(context.Context) ([]User, error) {
	var out []User
	for _, name := range f.order {
		if u := f.users[name]; u.Status == StatusPending {
			out = append(out, u.User)
		}
	}
	return out, nil
}

func (f *fakeStore) Approve(_ context.Context, id string, period time.Time, actorID string) (User, error) {
	f.actors = append(f.actors, actorID)
	u := f.byID(id)
	if u == nil {
		return User{}, ErrNotFound
	}
	if u.Status != StatusPending {
		return User{}, ErrNotPending
	}
	joined := period.Format("2006-01")
	u.Status, u.JoinedPeriod = StatusActive, &joined
	return u.User, nil
}

func (f *fakeStore) member(id string) (*fakeUser, error) {
	u := f.byID(id)
	switch {
	case u == nil || u.Role == RoleAdmin:
		return nil, ErrNotFound
	case u.Status == StatusPending:
		return nil, ErrNotApproved
	}
	return u, nil
}

func (f *fakeStore) SetJoinedPeriod(_ context.Context, id string, period time.Time, actorID string) (User, error) {
	u, err := f.member(id)
	if err != nil {
		return User{}, err
	}
	joined := period.Format("2006-01")
	if f.firstDepartureMonth != "" && joined > f.firstDepartureMonth {
		return User{}, ErrAfterDeparture
	}
	f.actors = append(f.actors, actorID)
	u.JoinedPeriod = &joined
	return u.User, nil
}

func (f *fakeStore) SetStatus(_ context.Context, id, status, actorID string) (User, error) {
	u, err := f.member(id)
	if err != nil {
		return User{}, err
	}
	f.actors = append(f.actors, actorID)
	u.Status = status
	if status == StatusInactive {
		for _, session := range f.sessions {
			if session.userID == u.ID {
				session.revoked = true
			}
		}
	}
	return u.User, nil
}

func (f *fakeStore) Reject(_ context.Context, id, actorID string) error {
	u := f.byID(id)
	if u == nil {
		return ErrNotFound
	}
	if u.Status != StatusPending {
		return ErrNotPending
	}
	f.actors = append(f.actors, actorID)
	delete(f.users, u.Username)
	return nil
}

func newTestHandler(s *fakeStore) (Handler, http.Handler) {
	h := NewHandler(s, testSecret)
	h.now = func() time.Time { return testNow }
	return h, httpx.Handler(nil, nil, h.Register)
}

func do(t *testing.T, h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return out
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	body := decode(t, w)
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func errorDetails(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	e, _ := decode(t, w)["error"].(map[string]any)
	details, _ := e["details"].(map[string]any)
	return details
}

func signIn(t *testing.T, h http.Handler, username string) []string {
	t.Helper()
	w := do(t, h, "POST", "/api/v1/auth/login", `{"username":"`+username+`","password":"correct horse"}`)
	if w.Code != 200 {
		t.Fatalf("sign-in = %d %s", w.Code, w.Body.String())
	}
	body := decode(t, w)
	return []string{"Authorization", "Bearer " + body["access_token"].(string), "x-session-hash", body["session_hash"].(string)}
}

func TestRegister(t *testing.T) {
	s := newFakeStore()
	_, h := newTestHandler(s)
	w := do(t, h, "POST", "/api/v1/auth/register", `{"username":"  Andi.P ","password":"correct horse","name":" Andi Putra "}`)
	if w.Code != 201 {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	want := `{"user":{"id":"00000000-0000-4000-8000-000000000001","joined_period":null,"name":"Andi Putra","role":"member","status":"pending","username":"andi.p"}}`
	var got, expected any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	_ = json.Unmarshal([]byte(want), &expected)
	if fmt.Sprint(got) != fmt.Sprint(expected) {
		t.Fatalf("body = %s", w.Body.String())
	}
	stored := s.users["andi.p"]
	if stored == nil || stored.hash == "correct horse" || !verifyPassword(stored.hash, "correct horse") {
		t.Fatalf("stored = %+v", stored)
	}
	if len(s.sessions) != 0 {
		t.Fatal("registration created a session")
	}
	if w := do(t, h, "POST", "/api/v1/auth/register", `{"username":"ANDI.P","password":"correct horse","name":"Other"}`); w.Code != 409 || errorCode(t, w) != "USERNAME_TAKEN" {
		t.Fatalf("duplicate = %d %s", w.Code, w.Body.String())
	}
}

func TestRegisterRejectsInvalidInput(t *testing.T) {
	_, h := newTestHandler(newFakeStore())
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"short username":    {`{"username":"an","password":"correct horse","name":"A"}`, 422, "VALIDATION_FAILED"},
		"long username":     {`{"username":"` + strings.Repeat("a", 31) + `","password":"correct horse","name":"A"}`, 422, "VALIDATION_FAILED"},
		"username symbols":  {`{"username":"andi p","password":"correct horse","name":"A"}`, 422, "VALIDATION_FAILED"},
		"username dash":     {`{"username":"andi-p","password":"correct horse","name":"A"}`, 422, "VALIDATION_FAILED"},
		"empty name":        {`{"username":"andi","password":"correct horse","name":"  "}`, 422, "VALIDATION_FAILED"},
		"nul in name":       {`{"username":"andi","password":"correct horse","name":"a\u0000b"}`, 422, "VALIDATION_FAILED"},
		"newline in name":   {`{"username":"andi","password":"correct horse","name":"a\nb"}`, 422, "VALIDATION_FAILED"},
		"long name":         {`{"username":"andi","password":"correct horse","name":"` + strings.Repeat("n", 61) + `"}`, 422, "VALIDATION_FAILED"},
		"short password":    {`{"username":"andi","password":"1234567","name":"A"}`, 422, "VALIDATION_FAILED"},
		"long password":     {`{"username":"andi","password":"` + strings.Repeat("p", 129) + `","name":"A"}`, 422, "VALIDATION_FAILED"},
		"unknown field":     {`{"username":"andi","password":"correct horse","name":"A","role":"admin"}`, 400, "MALFORMED_JSON"},
		"malformed":         {`{"username":`, 400, "MALFORMED_JSON"},
		"trailing":          {`{"username":"andi","password":"correct horse","name":"A"} {}`, 400, "MALFORMED_JSON"},
		"over one mebibyte": {`{"name":"` + strings.Repeat("a", 1<<20) + `"}`, 413, "PAYLOAD_TOO_LARGE"},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(t, h, "POST", "/api/v1/auth/register", tc.body)
			if w.Code != tc.status || errorCode(t, w) != tc.code {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestLogin(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	w := do(t, h, "POST", "/api/v1/auth/login", `{"username":" ANDI ","password":"correct horse"}`)
	if w.Code != 200 {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	body := decode(t, w)
	user := body["user"].(map[string]any)
	if user["username"] != "andi" || user["role"] != "member" || user["joined_period"] != "2026-12" || user["id"] != s.users["andi"].ID {
		t.Fatalf("user = %v", user)
	}
	expires := testNow.Add(7 * 24 * time.Hour)
	if body["expires_at"] != expires.Format(time.RFC3339) {
		t.Fatalf("expires_at = %v", body["expires_at"])
	}
	subject, err := parseToken(testSecret, body["access_token"].(string), testNow)
	if err != nil || subject != s.users["andi"].ID {
		t.Fatalf("subject = %q, error = %v", subject, err)
	}
	if _, err := parseToken(testSecret, body["access_token"].(string), expires.Add(-time.Second)); err != nil {
		t.Fatalf("token expired before the session: %v", err)
	}
	if _, err := parseToken(testSecret, body["access_token"].(string), expires); err == nil {
		t.Fatal("token outlived the session")
	}
	stored := s.sessions[hex.EncodeToString(sessionDigest(body["session_hash"].(string)))]
	if stored == nil || stored.userID != subject || !stored.expires.Equal(expires) {
		t.Fatalf("stored session = %+v", stored)
	}
	if len(s.confirmed) != 1 {
		t.Fatalf("confirmed = %v", s.confirmed)
	}
	second := do(t, h, "POST", "/api/v1/auth/login", `{"username":"andi","password":"correct horse"}`)
	if decode(t, second)["session_hash"] == body["session_hash"] || len(s.sessions) != 2 {
		t.Fatal("sign-ins share a session")
	}
}

func TestLoginRejectsWrongCredentialsIdentically(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.add("budi", RoleMember, StatusPending)
	s.remaining = 3
	_, h := newTestHandler(s)
	var bodies []string
	for _, body := range []string{`{"username":"andi","password":"wrong horse"}`, `{"username":"ghost","password":"wrong horse"}`, `{"username":"budi","password":"wrong horse"}`, `{"username":"not a name!","password":"wrong horse"}`, `{"username":"ghost","password":"password for unknown usernames"}`} {
		w := do(t, h, "POST", "/api/v1/auth/login", body)
		if w.Code != 401 || errorCode(t, w) != "INVALID_CREDENTIALS" || errorDetails(t, w)["remaining"] != float64(3) {
			t.Fatalf("%s = %d %s", body, w.Code, w.Body.String())
		}
		bodies = append(bodies, w.Body.String())
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Fatalf("responses differ: %s vs %s", b, bodies[0])
		}
	}
	if len(s.confirmed) != 0 || len(s.sessions) != 0 {
		t.Fatal("a failed sign-in was confirmed or created a session")
	}
	if got := s.reserved[3].username; got != "" {
		t.Fatalf("invalid username reserved as %q", got)
	}
}

func TestLoginStatuses(t *testing.T) {
	s := newFakeStore()
	s.add("pending", RoleMember, StatusPending)
	s.add("inactive", RoleMember, StatusInactive)
	_, h := newTestHandler(s)
	for username, code := range map[string]string{"pending": "ACCOUNT_PENDING", "inactive": "ACCOUNT_INACTIVE"} {
		w := do(t, h, "POST", "/api/v1/auth/login", `{"username":"`+username+`","password":"correct horse"}`)
		if w.Code != 403 || errorCode(t, w) != code {
			t.Fatalf("%s = %d %s", username, w.Code, w.Body.String())
		}
	}
	if len(s.sessions) != 0 || len(s.confirmed) != 2 {
		t.Fatalf("sessions = %d, confirmed = %v", len(s.sessions), s.confirmed)
	}
}

func TestLoginLocked(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.locked = &LockedError{RetryAfter: 90*time.Second + time.Millisecond}
	_, h := newTestHandler(s)
	w := do(t, h, "POST", "/api/v1/auth/login", `{"username":"andi","password":"correct horse"}`)
	if w.Code != 429 || errorCode(t, w) != "LOCKED" || errorDetails(t, w)["retry_after"] != float64(91) {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	if s.credentials != 0 || len(s.sessions) != 0 {
		t.Fatal("a locked sign-in checked the password")
	}
}

func TestLoginUsesPeerAddressOnly(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	do(t, h, "POST", "/api/v1/auth/login", `{"username":"andi","password":"wrong horse"}`, "X-Forwarded-For", "203.0.113.9")
	want := sha256.Sum256([]byte("192.0.2.1"))
	if len(s.reserved) != 1 || !bytes.Equal(s.reserved[0].ipHash, want[:]) {
		t.Fatalf("reserved = %+v", s.reserved)
	}
}

func TestLoginRejectsMalformedBodies(t *testing.T) {
	_, h := newTestHandler(newFakeStore())
	for _, body := range []string{`{"username":`, `{"username":"a","password":"b","extra":1}`, ``} {
		if w := do(t, h, "POST", "/api/v1/auth/login", body); w.Code != 400 || errorCode(t, w) != "MALFORMED_JSON" {
			t.Fatalf("%q = %d %s", body, w.Code, w.Body.String())
		}
	}
}

func TestProtectedRoutesRequireLiveSession(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.add("budi", RoleMember, StatusActive)
	s.add("citra", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	andi, budi := signIn(t, h, "andi"), signIn(t, h, "budi")
	if w := do(t, h, "GET", "/api/v1/me", "", andi...); w.Code != 200 {
		t.Fatalf("valid session = %d %s", w.Code, w.Body.String())
	}
	late, _ := newTestHandler(s)
	late.now = func() time.Time { return testNow.Add(8 * 24 * time.Hour) }
	lateH := httpx.Handler(nil, nil, late.Register)
	revoked := signIn(t, h, "andi")
	do(t, h, "POST", "/api/v1/auth/logout", "", revoked...)
	expired := signIn(t, h, "andi")
	s.sessions[hex.EncodeToString(sessionDigest(expired[3]))].expires = testNow.Add(-time.Second)
	inactive := signIn(t, h, "citra")
	s.users["citra"].Status = StatusInactive
	other := signIn(t, h, "andi")
	for name, tc := range map[string]struct {
		handler http.Handler
		headers []string
	}{
		"no headers":            {h, nil},
		"no session hash":       {h, andi[:2]},
		"no bearer":             {h, andi[2:]},
		"empty bearer":          {h, []string{"Authorization", "Bearer ", "x-session-hash", andi[3]}},
		"basic scheme":          {h, []string{"Authorization", "Basic " + strings.Split(andi[1], " ")[1], "x-session-hash", andi[3]}},
		"garbage token":         {h, []string{"Authorization", "Bearer abc.def.ghi", "x-session-hash", andi[3]}},
		"expired token":         {lateH, andi},
		"unknown session":       {h, []string{"Authorization", andi[1], "x-session-hash", "unknown"}},
		"revoked session":       {h, revoked},
		"expired session":       {h, expired},
		"inactive user":         {h, inactive},
		"token of another user": {h, []string{"Authorization", budi[1], "x-session-hash", other[3]}},
		"session of another":    {h, []string{"Authorization", budi[1], "x-session-hash", other[3]}},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(t, tc.handler, "GET", "/api/v1/me", "", tc.headers...)
			if w.Code != 401 || errorCode(t, w) != "UNAUTHENTICATED" {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestMe(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.add("admin", RoleAdmin, StatusActive)
	_, h := newTestHandler(s)
	w := do(t, h, "GET", "/api/v1/me", "", signIn(t, h, "andi")...)
	user := decode(t, w)["user"].(map[string]any)
	if w.Code != 200 || user["username"] != "andi" || user["role"] != "member" || user["joined_period"] != "2026-12" {
		t.Fatalf("member = %d %s", w.Code, w.Body.String())
	}
	w = do(t, h, "GET", "/api/v1/me", "", signIn(t, h, "admin")...)
	user = decode(t, w)["user"].(map[string]any)
	if w.Code != 200 || user["role"] != "admin" || user["joined_period"] != nil {
		t.Fatalf("admin = %d %s", w.Code, w.Body.String())
	}
}

func TestLogoutRevokesOnlyThePresentingSession(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	first, second := signIn(t, h, "andi"), signIn(t, h, "andi")
	if w := do(t, h, "POST", "/api/v1/auth/logout", "", first...); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("logout = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, h, "GET", "/api/v1/me", "", first...); w.Code != 401 {
		t.Fatalf("logged-out session = %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/v1/me", "", second...); w.Code != 200 {
		t.Fatalf("other session = %d", w.Code)
	}
	if w := do(t, h, "POST", "/api/v1/auth/logout", ""); w.Code != 401 {
		t.Fatalf("anonymous logout = %d", w.Code)
	}
}

func TestChangePassword(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	current, other := signIn(t, h, "andi"), signIn(t, h, "andi")
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"wrong current": {`{"current_password":"wrong horse","new_password":"new password"}`, 403, "WRONG_PASSWORD"},
		"short new":     {`{"current_password":"correct horse","new_password":"short"}`, 422, "VALIDATION_FAILED"},
		"long new":      {`{"current_password":"correct horse","new_password":"` + strings.Repeat("p", 129) + `"}`, 422, "VALIDATION_FAILED"},
		"unknown field": {`{"current_password":"correct horse","new_password":"new password","x":1}`, 400, "MALFORMED_JSON"},
		"both wrong":    {`{"current_password":"wrong horse","new_password":"short"}`, 422, "VALIDATION_FAILED"},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(t, h, "POST", "/api/v1/auth/password", tc.body, current...)
			if w.Code != tc.status || errorCode(t, w) != tc.code {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
		})
	}
	if !verifyPassword(s.users["andi"].hash, "correct horse") {
		t.Fatal("a rejected change altered the password")
	}
	if w := do(t, h, "POST", "/api/v1/auth/password", `{"current_password":"correct horse","new_password":"new password"}`, current...); w.Code != 204 {
		t.Fatalf("change = %d %s", w.Code, w.Body.String())
	}
	if !verifyPassword(s.users["andi"].hash, "new password") || verifyPassword(s.users["andi"].hash, "correct horse") {
		t.Fatal("the stored hash was not replaced")
	}
	if w := do(t, h, "GET", "/api/v1/me", "", current...); w.Code != 200 {
		t.Fatalf("presenting session = %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/v1/me", "", other...); w.Code != 401 {
		t.Fatalf("other session = %d", w.Code)
	}
	if w := do(t, h, "POST", "/api/v1/auth/password", `{"current_password":"a","new_password":"b"}`); w.Code != 401 {
		t.Fatalf("anonymous change = %d", w.Code)
	}
}

func TestChangePasswordCountsThroughTheSignInLockout(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.remaining = 3
	_, h := newTestHandler(s)
	session := signIn(t, h, "andi")
	s.reserved, s.confirmed = nil, nil
	wrong := `{"current_password":"wrong horse","new_password":"new password"}`
	w := do(t, h, "POST", "/api/v1/auth/password", wrong, session...)
	if w.Code != 403 || errorCode(t, w) != "WRONG_PASSWORD" || errorDetails(t, w)["remaining"] != float64(3) {
		t.Fatalf("wrong current = %d %s", w.Code, w.Body.String())
	}
	if len(s.reserved) != 1 || s.reserved[0].username != "andi" || len(s.confirmed) != 0 {
		t.Fatalf("reserved = %+v, confirmed = %v", s.reserved, s.confirmed)
	}
	want := sha256.Sum256([]byte("192.0.2.1"))
	if !bytes.Equal(s.reserved[0].ipHash, want[:]) {
		t.Fatal("the attempt was not recorded for the peer address")
	}
	if w := do(t, h, "POST", "/api/v1/auth/password", `{"current_password":"correct horse","new_password":"new password"}`, session...); w.Code != 204 || len(s.confirmed) != 1 || s.confirmed[0] != 2 {
		t.Fatalf("correct current = %d, confirmed = %v", w.Code, s.confirmed)
	}
	s.locked = &LockedError{RetryAfter: 30 * time.Second}
	lookups := s.hashLookups
	for _, current := range []string{"new password", "wrong horse"} {
		w = do(t, h, "POST", "/api/v1/auth/password", `{"current_password":"`+current+`","new_password":"third password"}`, session...)
		if w.Code != 429 || errorCode(t, w) != "LOCKED" || errorDetails(t, w)["retry_after"] != float64(30) {
			t.Fatalf("locked with %q = %d %s", current, w.Code, w.Body.String())
		}
	}
	if s.hashLookups != lookups || !verifyPassword(s.users["andi"].hash, "new password") {
		t.Fatal("a locked request checked or changed the password")
	}
}

func TestChangePasswordValidationDoesNotConsumeAttempts(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	session := signIn(t, h, "andi")
	s.reserved = nil
	for _, body := range []string{`{"current_password":"wrong horse","new_password":"short"}`, `{"current_password":`} {
		do(t, h, "POST", "/api/v1/auth/password", body, session...)
	}
	if len(s.reserved) != 0 {
		t.Fatalf("reserved = %+v", s.reserved)
	}
}

func TestAdminRoutesRequireAdmin(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.add("admin", RoleAdmin, StatusActive)
	pending := s.add("budi", RoleMember, StatusPending)
	_, h := newTestHandler(s)
	member := signIn(t, h, "andi")
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/registrations"},
		{"POST", "/api/v1/admin/registrations/" + pending.ID + "/approve"},
		{"POST", "/api/v1/admin/registrations/" + pending.ID + "/reject"},
		{"PUT", "/api/v1/admin/members/" + pending.ID + "/joined-period"},
		{"PUT", "/api/v1/admin/members/" + pending.ID + "/status"},
	} {
		if w := do(t, h, route.method, route.path, "", member...); w.Code != 403 || errorCode(t, w) != "FORBIDDEN" {
			t.Fatalf("%s %s as member = %d %s", route.method, route.path, w.Code, w.Body.String())
		}
		if w := do(t, h, route.method, route.path, ""); w.Code != 401 {
			t.Fatalf("%s %s anonymous = %d", route.method, route.path, w.Code)
		}
	}
	if pending.Status != StatusPending {
		t.Fatal("a member changed a registration")
	}
}

func TestRegistrations(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	_, h := newTestHandler(s)
	admin := signIn(t, h, "admin")
	if w := do(t, h, "GET", "/api/v1/admin/registrations", "", admin...); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty list = %d %s", w.Code, w.Body.String())
	}
	first, second := s.add("budi", RoleMember, StatusPending), s.add("citra", RoleMember, StatusPending)
	w := do(t, h, "GET", "/api/v1/admin/registrations", "", admin...)
	var list []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0]["id"] != first.ID || list[1]["id"] != second.ID || list[0]["status"] != "pending" {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
}

func TestApprove(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	_, h := newTestHandler(s)
	admin := signIn(t, h, "admin")
	for name, tc := range map[string]struct {
		body   string
		status int
		joined any
	}{
		"default month": {``, 200, "2026-12"},
		"empty object":  {`{}`, 200, "2026-12"},
		"past month":    {`{"joined_period":"2026-01"}`, 200, "2026-01"},
		"current month": {`{"joined_period":"2026-12"}`, 200, "2026-12"},
		"future month":  {`{"joined_period":"2027-01"}`, 422, nil},
		"before 2000":   {`{"joined_period":"1999-12"}`, 422, nil},
		"year zero":     {`{"joined_period":"0000-01"}`, 422, nil},
		"first allowed": {`{"joined_period":"2000-01"}`, 200, "2000-01"},
		"invalid month": {`{"joined_period":"2026-13"}`, 422, nil},
		"single digit":  {`{"joined_period":"2026-1"}`, 422, nil},
		"date":          {`{"joined_period":"2026-12-01"}`, 422, nil},
		"text":          {`{"joined_period":"december"}`, 422, nil},
		"null":          {`{"joined_period":null}`, 200, "2026-12"},
		"unknown field": {`{"month":"2026-12"}`, 400, nil},
		"malformed":     {`{"joined_period":`, 400, nil},
	} {
		t.Run(name, func(t *testing.T) {
			pending := s.add(strings.ReplaceAll(name, " ", "")+"x", RoleMember, StatusPending)
			w := do(t, h, "POST", "/api/v1/admin/registrations/"+pending.ID+"/approve", tc.body, admin...)
			if w.Code != tc.status {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
			if tc.status == 200 {
				user := decode(t, w)
				if user["status"] != "active" || user["joined_period"] != tc.joined || user["id"] != pending.ID {
					t.Fatalf("body = %s", w.Body.String())
				}
			} else if pending.Status != StatusPending {
				t.Fatal("a rejected approval changed the registration")
			}
		})
	}
}

func TestApproveDefaultsToTheJakartaMonth(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	pending := s.add("budi", RoleMember, StatusPending)
	h, _ := newTestHandler(s)
	h.now = func() time.Time { return time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC) }
	handler := httpx.Handler(nil, nil, h.Register)
	admin := signIn(t, handler, "admin")
	w := do(t, handler, "POST", "/api/v1/admin/registrations/"+pending.ID+"/approve", "", admin...)
	if w.Code != 200 || decode(t, w)["joined_period"] != "2027-01" {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
}

func TestApproveAndRejectErrors(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	active := s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	admin := signIn(t, h, "admin")
	for _, action := range []string{"approve", "reject"} {
		for name, tc := range map[string]struct {
			id     string
			status int
			code   string
		}{
			"unknown id":  {"00000000-0000-4000-8000-0000000000ff", 404, "NOT_FOUND"},
			"not a uuid":  {"not-a-uuid", 404, "NOT_FOUND"},
			"not pending": {active.ID, 409, "NOT_PENDING"},
		} {
			t.Run(action+" "+name, func(t *testing.T) {
				w := do(t, h, "POST", "/api/v1/admin/registrations/"+tc.id+"/"+action, "", admin...)
				if w.Code != tc.status || errorCode(t, w) != tc.code {
					t.Fatalf("status = %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestReject(t *testing.T) {
	s := newFakeStore()
	adminUser := s.add("admin", RoleAdmin, StatusActive)
	pending := s.add("budi", RoleMember, StatusPending)
	_, h := newTestHandler(s)
	admin := signIn(t, h, "admin")
	if w := do(t, h, "POST", "/api/v1/admin/registrations/"+pending.ID+"/reject", "", admin...); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("reject = %d %s", w.Code, w.Body.String())
	}
	if _, ok := s.users["budi"]; ok {
		t.Fatal("the rejected registration still exists")
	}
	if !slices.Equal(s.actors, []string{adminUser.ID}) {
		t.Fatalf("actors = %v", s.actors)
	}
	if w := do(t, h, "POST", "/api/v1/auth/register", `{"username":"budi","password":"correct horse","name":"Budi"}`); w.Code != 201 {
		t.Fatalf("username was not freed = %d", w.Code)
	}
}

func TestApproveRecordsTheAdminAsActor(t *testing.T) {
	s := newFakeStore()
	admin := s.add("admin", RoleAdmin, StatusActive)
	pending := s.add("budi", RoleMember, StatusPending)
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	if w := do(t, h, "POST", "/api/v1/admin/registrations/"+pending.ID+"/approve", "", session...); w.Code != 200 {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	if len(s.actors) != 1 || s.actors[0] != admin.ID {
		t.Fatalf("actors = %v", s.actors)
	}
}

func TestJoinedPeriodCorrectionAcceptsMonthsFrom2000ThroughTheCurrentMonthOnly(t *testing.T) {
	s := newFakeStore()
	admin := s.add("admin", RoleAdmin, StatusActive)
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	for name, tc := range map[string]struct {
		body   string
		status int
		joined any
	}{
		"earlier month": {`{"joined_period":"2026-01"}`, 200, "2026-01"},
		"current month": {`{"joined_period":"2026-12"}`, 200, "2026-12"},
		"first allowed": {`{"joined_period":"2000-01"}`, 200, "2000-01"},
		"future month":  {`{"joined_period":"2027-01"}`, 422, nil},
		"before 2000":   {`{"joined_period":"1999-12"}`, 422, nil},
		"invalid month": {`{"joined_period":"2026-13"}`, 422, nil},
		"date":          {`{"joined_period":"2026-12-01"}`, 422, nil},
		"null":          {`{"joined_period":null}`, 422, nil},
		"empty object":  {`{}`, 422, nil},
		"unknown field": {`{"month":"2026-12"}`, 400, nil},
		"malformed":     {`{"joined_period":`, 400, nil},
	} {
		t.Run(name, func(t *testing.T) {
			member := s.add(strings.ReplaceAll(name, " ", "")+"x", RoleMember, StatusActive)
			w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/joined-period", tc.body, session...)
			if w.Code != tc.status {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
			if tc.status == 200 {
				if user := decode(t, w); user["joined_period"] != tc.joined || user["id"] != member.ID || user["status"] != "active" {
					t.Fatalf("body = %s", w.Body.String())
				}
			} else if *member.JoinedPeriod != "2026-12" {
				t.Fatal("a rejected correction changed the member")
			}
		})
	}
	if !slices.Equal(s.actors, []string{admin.ID, admin.ID, admin.ID}) {
		t.Fatalf("actors = %v", s.actors)
	}
}

func TestSetJoinedPeriodWorksForAnInactiveMember(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	member := s.add("andi", RoleMember, StatusInactive)
	joined := "2026-12"
	member.JoinedPeriod = &joined
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/joined-period", `{"joined_period":"2026-02"}`, session...)
	if w.Code != 200 || decode(t, w)["status"] != "inactive" {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
}

func TestSetJoinedPeriodMustNotPassTheFirstDeparture(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	member := s.add("andi", RoleMember, StatusActive)
	s.firstDepartureMonth = "2026-03"
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	if w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/joined-period", `{"joined_period":"2026-03"}`, session...); w.Code != 200 {
		t.Fatalf("departure month = %d %s", w.Code, w.Body.String())
	}
	w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/joined-period", `{"joined_period":"2026-04"}`, session...)
	if w.Code != 422 || errorCode(t, w) != "VALIDATION_FAILED" || *member.JoinedPeriod != "2026-03" {
		t.Fatalf("after departure = %d %s", w.Code, w.Body.String())
	}
}

func TestAdminDeactivatesAndReactivatesAMember(t *testing.T) {
	s := newFakeStore()
	admin := s.add("admin", RoleAdmin, StatusActive)
	member := s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/status", `{"status":"inactive"}`, session...)
	if user := decode(t, w); w.Code != 200 || user["status"] != "inactive" || user["id"] != member.ID || user["joined_period"] != "2026-12" {
		t.Fatalf("deactivate = %d %s", w.Code, w.Body.String())
	}
	w = do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/status", `{"status":"active"}`, session...)
	if w.Code != 200 || decode(t, w)["status"] != "active" {
		t.Fatalf("reactivate = %d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(s.actors, []string{admin.ID, admin.ID}) {
		t.Fatalf("actors = %v", s.actors)
	}
}

func TestSetStatusRejectsInvalidValues(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	member := s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"pending":       {`{"status":"pending"}`, 422},
		"unknown":       {`{"status":"banned"}`, 422},
		"capitalized":   {`{"status":"Inactive"}`, 422},
		"empty":         {`{"status":""}`, 422},
		"missing":       {`{}`, 422},
		"null":          {`{"status":null}`, 422},
		"unknown field": {`{"state":"inactive"}`, 400},
		"malformed":     {`{"status":`, 400},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/status", tc.body, session...)
			if w.Code != tc.status || member.Status != StatusActive {
				t.Fatalf("status = %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestMemberCommandsRefuseUnknownAdminAndPendingTargets(t *testing.T) {
	s := newFakeStore()
	admin := s.add("admin", RoleAdmin, StatusActive)
	pending := s.add("budi", RoleMember, StatusPending)
	_, h := newTestHandler(s)
	session := signIn(t, h, "admin")
	for name, tc := range map[string]struct {
		id     string
		status int
		code   string
	}{
		"unknown id":           {"00000000-0000-4000-8000-0000000000ff", 404, "NOT_FOUND"},
		"not a uuid":           {"not-a-uuid", 404, "NOT_FOUND"},
		"the admin":            {admin.ID, 404, "NOT_FOUND"},
		"pending registration": {pending.ID, 409, "NOT_APPROVED"},
	} {
		for command, body := range map[string]string{"joined-period": `{"joined_period":"2026-01"}`, "status": `{"status":"inactive"}`} {
			t.Run(command+" "+name, func(t *testing.T) {
				w := do(t, h, "PUT", "/api/v1/admin/members/"+tc.id+"/"+command, body, session...)
				if w.Code != tc.status || errorCode(t, w) != tc.code {
					t.Fatalf("status = %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
	if pending.Status != StatusPending || admin.Status != StatusActive {
		t.Fatal("a rejected command changed a user")
	}
}

func TestLoginRefusesASessionOnceTheMemberIsDeactivated(t *testing.T) {
	s := newFakeStore()
	s.add("andi", RoleMember, StatusActive)
	s.deactivateOnLogin = "andi"
	_, h := newTestHandler(s)
	w := do(t, h, "POST", "/api/v1/auth/login", `{"username":"andi","password":"correct horse"}`)
	if w.Code != 403 || errorCode(t, w) != "ACCOUNT_INACTIVE" || len(s.sessions) != 0 {
		t.Fatalf("status = %d %s, sessions = %d", w.Code, w.Body.String(), len(s.sessions))
	}
}

func TestDeactivationEndsEverySessionEvenAfterReactivation(t *testing.T) {
	s := newFakeStore()
	s.add("admin", RoleAdmin, StatusActive)
	member := s.add("andi", RoleMember, StatusActive)
	_, h := newTestHandler(s)
	admin, old := signIn(t, h, "admin"), signIn(t, h, "andi")
	for _, status := range []string{"inactive", "active"} {
		if w := do(t, h, "PUT", "/api/v1/admin/members/"+member.ID+"/status", `{"status":"`+status+`"}`, admin...); w.Code != 200 {
			t.Fatalf("%s = %d %s", status, w.Code, w.Body.String())
		}
	}
	if w := do(t, h, "GET", "/api/v1/me", "", old...); w.Code != 401 || errorCode(t, w) != "UNAUTHENTICATED" {
		t.Fatalf("old session = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, h, "GET", "/api/v1/me", "", signIn(t, h, "andi")...); w.Code != 200 {
		t.Fatalf("fresh session = %d", w.Code)
	}
}
