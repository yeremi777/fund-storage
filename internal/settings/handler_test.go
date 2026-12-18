package settings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

type fakeStore struct {
	current Settings
	writes  int
	actor   string
}

func (f *fakeStore) Current(context.Context) (Settings, error) { return f.current, nil }

func (f *fakeStore) Update(_ context.Context, actorID string, p Patch) (Settings, error) {
	next, changed, err := Apply(f.current, p)
	if err != nil {
		return Settings{}, err
	}
	if changed {
		f.current, f.actor = next, actorID
		f.writes++
	}
	return f.current, nil
}

func fakeRequire(adminOnly bool) func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			role := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if role == "" {
				httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
				return
			}
			if adminOnly && role != auth.RoleAdmin {
				httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Admin access is required.")
				return
			}
			next(w, r, auth.User{ID: "actor-" + role, Role: role})
		}
	}
}

func send(store Store, method, body, role string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	NewHandler(store, fakeRequire(false), fakeRequire(true)).Register(mux)
	target := "/api/v1/settings"
	if method == http.MethodPatch {
		target = "/api/v1/admin/settings"
	}
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if role != "" {
		r.Header.Set("Authorization", "Bearer "+role)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestGetReturnsTheDefaultsForAnySignedInUser(t *testing.T) {
	w := send(&fakeStore{current: Defaults}, http.MethodGet, "", auth.RoleMember)
	want := `{"app_name":"Fund Storage","bank_name":null,"account_holder":null,"account_number":null,"reminder_day":1}`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	if w := send(&fakeStore{current: Defaults}, http.MethodGet, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status %d", w.Code)
	}
}

func TestPatchReturnsTheSavedRepresentation(t *testing.T) {
	store := &fakeStore{current: Defaults}
	w := send(store, http.MethodPatch, `{"reminder_day":25,"bank_name":"BCA","account_holder":"Yeremi","account_number":"0012345678"}`, auth.RoleAdmin)
	want := `{"app_name":"Fund Storage","bank_name":"BCA","account_holder":"Yeremi","account_number":"0012345678","reminder_day":25}`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want || store.actor != "actor-admin" {
		t.Fatalf("status %d body %s actor %q", w.Code, w.Body, store.actor)
	}
}

func TestPatchOfCurrentValuesWritesNothing(t *testing.T) {
	store := &fakeStore{current: Defaults}
	if w := send(store, http.MethodPatch, `{"reminder_day":1}`, auth.RoleAdmin); w.Code != http.StatusOK || store.writes != 0 {
		t.Fatalf("status %d writes %d", w.Code, store.writes)
	}
}

func TestPatchInvalidValuesReturn422(t *testing.T) {
	for _, body := range []string{`{}`, `{"reminder_day":29}`, `{"bank_name":"BCA"}`, `{"app_name":""}`} {
		store := &fakeStore{current: Defaults}
		w := send(store, http.MethodPatch, body, auth.RoleAdmin)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"VALIDATION_FAILED"`) || store.writes != 0 {
			t.Errorf("%s: status %d body %s", body, w.Code, w.Body)
		}
	}
}

func TestPatchRejectsMalformedAndUnknownFields(t *testing.T) {
	for _, body := range []string{`{`, `{"currency":"IDR"}`, `{"account_number":12345}`} {
		w := send(&fakeStore{current: Defaults}, http.MethodPatch, body, auth.RoleAdmin)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"MALFORMED_JSON"`) {
			t.Errorf("%s: status %d body %s", body, w.Code, w.Body)
		}
	}
}

func TestPatchIsAdminOnly(t *testing.T) {
	store := &fakeStore{current: Defaults}
	if w := send(store, http.MethodPatch, `{"reminder_day":5}`, auth.RoleMember); w.Code != http.StatusForbidden || store.writes != 0 {
		t.Fatalf("status %d writes %d", w.Code, store.writes)
	}
}

func TestStoreFailureIs500(t *testing.T) {
	w := send(failingStore{}, http.MethodGet, "", auth.RoleAdmin)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "boom") {
		t.Fatalf("internal error leaked: %s", w.Body)
	}
}

type failingStore struct{}

func (failingStore) Current(context.Context) (Settings, error) { return Settings{}, errors.New("boom") }
func (failingStore) Update(context.Context, string, Patch) (Settings, error) {
	return Settings{}, errors.New("boom")
}
