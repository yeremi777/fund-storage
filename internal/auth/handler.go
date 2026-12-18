package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/httpx"
)

var (
	usernamePattern = regexp.MustCompile(`^[a-z0-9_.]{3,30}$`)
	uuidPattern     = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	jakarta         = time.FixedZone("WIB", 7*60*60)
	dummyHash       = sync.OnceValues(func() (string, error) { return hashPassword("password for unknown usernames") })
)

type store interface {
	CreatePending(ctx context.Context, user NewUser) (User, error)
	ReserveAttempt(ctx context.Context, username string, ipHash []byte) (Attempt, error)
	ConfirmAttempt(ctx context.Context, id int64) error
	Credentials(ctx context.Context, username string) (Credential, error)
	CreateSession(ctx context.Context, userID string, digest []byte, expiresAt time.Time) error
	SessionUser(ctx context.Context, userID string, digest []byte) (User, error)
	RevokeSession(ctx context.Context, userID string, digest []byte) error
	PasswordHash(ctx context.Context, userID string) (string, error)
	ChangePassword(ctx context.Context, userID string, keep []byte, passwordHash string) error
	Pending(ctx context.Context) ([]User, error)
	Approve(ctx context.Context, id string, period time.Time, actorID string) (User, error)
	Reject(ctx context.Context, id, actorID string) error
	SetJoinedPeriod(ctx context.Context, id string, period time.Time, actorID string) (User, error)
	SetStatus(ctx context.Context, id, status, actorID string) (User, error)
}

type Handler struct {
	store  store
	secret []byte
	now    func() time.Time
}

func NewHandler(s store, secret []byte) Handler {
	return Handler{store: s, secret: secret, now: time.Now}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.register)
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
	mux.HandleFunc("POST /api/v1/auth/logout", h.Require(h.logout))
	mux.HandleFunc("POST /api/v1/auth/password", h.Require(h.changePassword))
	mux.HandleFunc("GET /api/v1/me", h.Require(h.me))
	mux.HandleFunc("GET /api/v1/admin/registrations", h.RequireAdmin(h.listRegistrations))
	mux.HandleFunc("POST /api/v1/admin/registrations/{id}/approve", h.RequireAdmin(h.approve))
	mux.HandleFunc("POST /api/v1/admin/registrations/{id}/reject", h.RequireAdmin(h.reject))
	mux.HandleFunc("PUT /api/v1/admin/members/{id}/joined-period", h.RequireAdmin(h.setJoinedPeriod))
	mux.HandleFunc("PUT /api/v1/admin/members/{id}/status", h.RequireAdmin(h.setStatus))
}

type registration struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type passwordChange struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type approval struct {
	JoinedPeriod *string `json:"joined_period"`
}

type statusChange struct {
	Status *string `json:"status"`
}

type userBody struct {
	ID           string  `json:"id"`
	Username     string  `json:"username"`
	Name         string  `json:"name"`
	Role         string  `json:"role"`
	Status       string  `json:"status"`
	JoinedPeriod *string `json:"joined_period"`
}

func newUserBody(u User) userBody {
	return userBody{ID: u.ID, Username: u.Username, Name: u.Name, Role: u.Role, Status: u.Status, JoinedPeriod: u.JoinedPeriod}
}

func (h Handler) register(w http.ResponseWriter, r *http.Request) {
	input, ok := httpx.DecodeJSON[registration](w, r)
	if !ok {
		return
	}
	username := normalizeUsername(input.Username)
	name := strings.TrimSpace(input.Name)
	switch {
	case !usernamePattern.MatchString(username):
		validationFailed(w, "Username must be 3 to 30 characters of a-z, 0-9, underscore or dot.")
		return
	case !validName(name):
		validationFailed(w, "Name must be 1 to 60 characters without control characters.")
		return
	case !validPassword(input.Password):
		validationFailed(w, "Password must be 8 to 128 characters.")
		return
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		internalError(w, "hash password", err)
		return
	}
	user, err := h.store.CreatePending(r.Context(), NewUser{Username: username, PasswordHash: passwordHash, Name: name})
	if errors.Is(err, ErrUsernameTaken) {
		httpx.WriteError(w, http.StatusConflict, "USERNAME_TAKEN", "Username is already registered.")
		return
	}
	if err != nil {
		internalError(w, "register", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]userBody{"user": newUserBody(user)})
}

func (h Handler) login(w http.ResponseWriter, r *http.Request) {
	input, ok := httpx.DecodeJSON[credentials](w, r)
	if !ok {
		return
	}
	username := normalizeUsername(input.Username)
	if !usernamePattern.MatchString(username) {
		username = ""
	}
	attempt, err := h.store.ReserveAttempt(r.Context(), username, ipDigest(r.RemoteAddr))
	if locked(w, err) {
		return
	}
	if err != nil {
		internalError(w, "reserve sign-in attempt", err)
		return
	}
	credential := Credential{}
	if username != "" {
		credential, err = h.store.Credentials(r.Context(), username)
	} else {
		err = ErrNotFound
	}
	if errors.Is(err, ErrNotFound) {
		credential.PasswordHash, err = dummyHash()
	}
	if err != nil {
		internalError(w, "load credentials", err)
		return
	}
	if !verifyPassword(credential.PasswordHash, input.Password) || credential.User.ID == "" {
		httpx.WriteErrorDetails(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Username or password is incorrect.", map[string]any{"remaining": attempt.Remaining})
		return
	}
	if err := h.store.ConfirmAttempt(r.Context(), attempt.ID); err != nil {
		internalError(w, "confirm sign-in attempt", err)
		return
	}
	switch credential.User.Status {
	case StatusPending:
		httpx.WriteError(w, http.StatusForbidden, "ACCOUNT_PENDING", "Registration is waiting for admin approval.")
		return
	case StatusInactive:
		accountInactive(w)
		return
	}
	s, err := newSession(h.now())
	if err == nil {
		err = h.store.CreateSession(r.Context(), credential.User.ID, s.digest, s.expiresAt)
	}
	if errors.Is(err, ErrInactive) {
		accountInactive(w)
		return
	}
	if err != nil {
		internalError(w, "create session", err)
		return
	}
	token, err := signToken(h.secret, credential.User.ID, s.expiresAt)
	if err != nil {
		internalError(w, "sign token", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		AccessToken string    `json:"access_token"`
		SessionHash string    `json:"session_hash"`
		ExpiresAt   time.Time `json:"expires_at"`
		User        userBody  `json:"user"`
	}{token, s.identifier, s.expiresAt.UTC(), newUserBody(credential.User)})
}

func (h Handler) logout(w http.ResponseWriter, r *http.Request, user User) {
	if err := h.store.RevokeSession(r.Context(), user.ID, presentedDigest(r)); err != nil {
		internalError(w, "revoke session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h Handler) me(w http.ResponseWriter, _ *http.Request, user User) {
	writeJSON(w, http.StatusOK, map[string]userBody{"user": newUserBody(user)})
}

func (h Handler) changePassword(w http.ResponseWriter, r *http.Request, user User) {
	input, ok := httpx.DecodeJSON[passwordChange](w, r)
	if !ok {
		return
	}
	if !validPassword(input.NewPassword) {
		validationFailed(w, "New password must be 8 to 128 characters.")
		return
	}
	attempt, err := h.store.ReserveAttempt(r.Context(), user.Username, ipDigest(r.RemoteAddr))
	if locked(w, err) {
		return
	}
	if err != nil {
		internalError(w, "reserve password attempt", err)
		return
	}
	current, err := h.store.PasswordHash(r.Context(), user.ID)
	if err != nil {
		internalError(w, "load password hash", err)
		return
	}
	if !verifyPassword(current, input.CurrentPassword) {
		httpx.WriteErrorDetails(w, http.StatusForbidden, "WRONG_PASSWORD", "Current password is incorrect.", map[string]any{"remaining": attempt.Remaining})
		return
	}
	if err := h.store.ConfirmAttempt(r.Context(), attempt.ID); err != nil {
		internalError(w, "confirm password attempt", err)
		return
	}
	passwordHash, err := hashPassword(input.NewPassword)
	if err != nil {
		internalError(w, "hash password", err)
		return
	}
	if err := h.store.ChangePassword(r.Context(), user.ID, presentedDigest(r), passwordHash); err != nil {
		internalError(w, "change password", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h Handler) listRegistrations(w http.ResponseWriter, r *http.Request, _ User) {
	pending, err := h.store.Pending(r.Context())
	if err != nil {
		internalError(w, "list registrations", err)
		return
	}
	bodies := make([]userBody, 0, len(pending))
	for _, u := range pending {
		bodies = append(bodies, newUserBody(u))
	}
	writeJSON(w, http.StatusOK, bodies)
}

func (h Handler) approve(w http.ResponseWriter, r *http.Request, admin User) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		notFound(w)
		return
	}
	var input approval
	if r.ContentLength != 0 {
		var ok bool
		if input, ok = httpx.DecodeJSON[approval](w, r); !ok {
			return
		}
	}
	period := h.currentMonth()
	if input.JoinedPeriod != nil {
		var ok bool
		if period, ok = h.parseJoinedPeriod(w, *input.JoinedPeriod); !ok {
			return
		}
	}
	user, err := h.store.Approve(r.Context(), id, period, admin.ID)
	if registrationError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, newUserBody(user))
}

func (h Handler) setJoinedPeriod(w http.ResponseWriter, r *http.Request, admin User) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		memberNotFound(w)
		return
	}
	input, ok := httpx.DecodeJSON[approval](w, r)
	if !ok {
		return
	}
	if input.JoinedPeriod == nil {
		validationFailed(w, "joined_period is required.")
		return
	}
	period, ok := h.parseJoinedPeriod(w, *input.JoinedPeriod)
	if !ok {
		return
	}
	user, err := h.store.SetJoinedPeriod(r.Context(), id, period, admin.ID)
	if memberError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, newUserBody(user))
}

func (h Handler) setStatus(w http.ResponseWriter, r *http.Request, admin User) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		memberNotFound(w)
		return
	}
	input, ok := httpx.DecodeJSON[statusChange](w, r)
	if !ok {
		return
	}
	if input.Status == nil || (*input.Status != StatusActive && *input.Status != StatusInactive) {
		validationFailed(w, "status must be active or inactive.")
		return
	}
	user, err := h.store.SetStatus(r.Context(), id, *input.Status, admin.ID)
	if memberError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, newUserBody(user))
}

func (h Handler) reject(w http.ResponseWriter, r *http.Request, admin User) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		notFound(w)
		return
	}
	if registrationError(w, h.store.Reject(r.Context(), id, admin.ID)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h Handler) currentMonth() time.Time {
	current := h.now().In(jakarta)
	return time.Date(current.Year(), current.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (h Handler) parseJoinedPeriod(w http.ResponseWriter, raw string) (time.Time, bool) {
	parsed, err := time.Parse("2006-01", raw)
	if err != nil || parsed.After(h.currentMonth()) || parsed.Year() < 2000 {
		validationFailed(w, "joined_period must be a month as YYYY-MM from 2000-01 to the current month.")
		return time.Time{}, false
	}
	return parsed, true
}

// A route is limited to a signed-in user.
func (h Handler) Require(next func(http.ResponseWriter, *http.Request, User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		identifier := r.Header.Get("x-session-hash")
		userID, err := parseToken(h.secret, token, h.now())
		if !hasBearer || identifier == "" || err != nil {
			unauthenticated(w)
			return
		}
		user, err := h.store.SessionUser(r.Context(), userID, sessionDigest(identifier))
		if errors.Is(err, ErrNotFound) {
			unauthenticated(w)
			return
		}
		if err != nil {
			internalError(w, "load session", err)
			return
		}
		next(w, r, user)
	}
}

// A route is limited to the signed-in admin.
func (h Handler) RequireAdmin(next func(http.ResponseWriter, *http.Request, User)) http.HandlerFunc {
	return h.Require(func(w http.ResponseWriter, r *http.Request, user User) {
		if user.Role != RoleAdmin {
			httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Admin access is required.")
			return
		}
		next(w, r, user)
	})
}

func locked(w http.ResponseWriter, err error) bool {
	lock, ok := errors.AsType[*LockedError](err)
	if !ok {
		return false
	}
	retryAfter := int(math.Ceil(lock.RetryAfter.Seconds()))
	httpx.WriteErrorDetails(w, http.StatusTooManyRequests, "LOCKED", "Access is locked after too many failed attempts.", map[string]any{"retry_after": retryAfter})
	return true
}

func registrationError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		notFound(w)
	case errors.Is(err, ErrNotPending):
		httpx.WriteError(w, http.StatusConflict, "NOT_PENDING", "Registration is not pending.")
	default:
		internalError(w, "review registration", err)
	}
	return true
}

func memberError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		memberNotFound(w)
	case errors.Is(err, ErrNotApproved):
		httpx.WriteError(w, http.StatusConflict, "NOT_APPROVED", "Registration is not approved.")
	case errors.Is(err, ErrAfterDeparture):
		validationFailed(w, "joined_period must not be after the month the first active period closed.")
	default:
		internalError(w, "change member", err)
	}
	return true
}

func normalizeUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func validName(name string) bool {
	n := utf8.RuneCountInString(name)
	return n >= 1 && n <= 60 && !strings.ContainsFunc(name, unicode.IsControl)
}

func validPassword(password string) bool {
	n := utf8.RuneCountInString(password)
	return n >= 8 && n <= 128
}

func ipDigest(remoteAddr string) []byte {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	digest := sha256.Sum256([]byte(host))
	return digest[:]
}

func presentedDigest(r *http.Request) []byte {
	return sessionDigest(r.Header.Get("x-session-hash"))
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func validationFailed(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
}

func notFound(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Registration was not found.")
}

func accountInactive(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusForbidden, "ACCOUNT_INACTIVE", "User is inactive.")
}

func memberNotFound(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Member was not found.")
}

func unauthenticated(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
}

func internalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
}
