package docs

import (
	"bytes"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/yeremi777/fund-storage/internal/audit"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/deposits"
	"github.com/yeremi777/fund-storage/internal/ledger"
	"github.com/yeremi777/fund-storage/internal/outflows"
	"github.com/yeremi777/fund-storage/internal/rates"
	"github.com/yeremi777/fund-storage/internal/settings"
	"github.com/yeremi777/fund-storage/internal/status"
)

type routeRecorder struct{ patterns []string }

func (r *routeRecorder) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
}

func documentedOperations(contract string) map[string]bool {
	operations := map[string]bool{}
	path := ""
	inPaths := false
	for _, line := range strings.Split(contract, "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false
		case inPaths && regexp.MustCompile(`^  /\S*:$`).MatchString(line):
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		case inPaths && regexp.MustCompile(`^    (get|post|put|patch|delete):$`).MatchString(line):
			operations[strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(line), ":"))+" "+path] = true
		}
	}
	return operations
}

func documentedResponses(contract string) map[string][]string {
	responses := map[string][]string{}
	operation := ""
	path := ""
	inPaths := false
	for _, line := range strings.Split(contract, "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false
		case inPaths && regexp.MustCompile(`^  /\S*:$`).MatchString(line):
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		case inPaths && regexp.MustCompile(`^    (get|post|put|patch|delete):$`).MatchString(line):
			operation = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(line), ":")) + " " + path
		case inPaths && regexp.MustCompile(`^        '\d{3}':$`).MatchString(line):
			responses[operation] = append(responses[operation], strings.Trim(strings.TrimSpace(line), "':"))
		}
	}
	return responses
}

func TestContractDocumentsEveryResponseCode(t *testing.T) {
	documented := documentedResponses(string(Spec()))
	for operation, want := range map[string]string{
		"POST /api/v1/auth/register":                    "201,400,409,413,422,500",
		"POST /api/v1/auth/login":                       "200,400,401,403,413,429,500",
		"POST /api/v1/auth/logout":                      "204,401,500",
		"POST /api/v1/auth/password":                    "204,400,401,403,413,422,429,500",
		"GET /api/v1/me":                                "200,401,500",
		"GET /api/v1/admin/registrations":               "200,401,403,500",
		"POST /api/v1/admin/registrations/{id}/approve": "200,400,401,403,404,409,413,422,500",
		"POST /api/v1/admin/registrations/{id}/reject":  "204,401,403,404,409,500",
		"PUT /api/v1/admin/members/{id}/joined-period":  "200,400,401,403,404,409,413,422,500",
		"PUT /api/v1/admin/members/{id}/status":         "200,400,401,403,404,409,413,422,500",
		"POST /api/v1/deposits":                         "200,201,401,403,409,413,422,500",
		"GET /api/v1/deposits":                          "200,401,403,422,500",
		"GET /api/v1/deposits/{id}/proof":               "200,401,404,500",
		"GET /api/v1/admin/deposits":                    "200,401,403,422,500",
		"POST /api/v1/admin/deposits/{id}/approve":      "200,401,403,404,409,413,422,500",
		"POST /api/v1/admin/deposits/{id}/reject":       "200,400,401,403,404,409,413,422,500",
		"POST /api/v1/admin/expenses":                   "200,201,401,403,409,413,422,500",
		"GET /api/v1/expenses/{id}/proof":               "200,401,404,500",
		"POST /api/v1/admin/refunds":                    "200,201,400,401,403,404,409,413,422,500",
		"GET /api/v1/dues-rates":                        "200,401,500",
		"PUT /api/v1/admin/dues-rates/{month}":          "200,400,401,403,409,413,422,500",
		"GET /api/v1/settings":                          "200,401,500",
		"PATCH /api/v1/admin/settings":                  "200,400,401,403,413,422,500",
		"GET /api/v1/members":                           "200,401,500",
		"GET /api/v1/members/{id}/statement":            "200,401,404,409,422,500",
		"GET /api/v1/status":                            "200,401,409,422,500",
		"GET /api/v1/admin/audit":                       "200,401,403,422,500",
		"GET /api/v1/ledger":                            "200,401,409,422,500",
		"GET /api/v1/reports":                           "200,401,409,422,500",
	} {
		if got := strings.Join(documented[operation], ","); got != want {
			t.Errorf("%s documents %s, the handler can return %s", operation, got, want)
		}
	}
}

func TestEmbeddedContract(t *testing.T) {
	data, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, Spec()) {
		t.Fatal("embedded contract differs from source")
	}
	if !bytes.HasPrefix(data, []byte("openapi: 3.1.0\n")) {
		t.Fatal("contract is not OpenAPI 3.1.0")
	}
}

func TestContractDocumentsEveryRoute(t *testing.T) {
	var routes routeRecorder
	authHandler := auth.NewHandler(nil, nil)
	authHandler.Register(&routes)
	deposits.NewHandler(nil, authHandler.Require, authHandler.RequireAdmin).Register(&routes)
	outflows.NewHandler(nil, authHandler.Require, authHandler.RequireAdmin).Register(&routes)
	rates.NewHandler(nil, authHandler.Require, authHandler.RequireAdmin).Register(&routes)
	settings.NewHandler(nil, authHandler.Require, authHandler.RequireAdmin).Register(&routes)
	status.NewHandler(nil, authHandler.Require).Register(&routes)
	audit.NewHandler(nil, authHandler.RequireAdmin).Register(&routes)
	ledger.NewHandler(nil, authHandler.Require).Register(&routes)
	documented := documentedOperations(string(Spec()))
	want := append(routes.patterns, "GET /healthz", "GET /")
	for _, pattern := range want {
		if !documented[pattern] {
			t.Errorf("contract is missing %s", pattern)
		}
	}
	if len(documented) != len(want) {
		t.Errorf("contract documents %d operations, the server registers %d", len(documented), len(want))
	}
}

func TestContractReferencesResolve(t *testing.T) {
	contract := string(Spec())
	components := contract[strings.Index(contract, "\ncomponents:"):]
	for _, ref := range regexp.MustCompile(`\$ref: '#/components/(\w+)/(\w+)'`).FindAllStringSubmatch(contract, -1) {
		if !regexp.MustCompile(`(?m)^  ` + ref[1] + `:\n(?:(?:    .*)?\n)*?    ` + ref[2] + `:$`).MatchString(components) {
			t.Errorf("%s does not resolve", ref[0])
		}
	}
}

func TestContractDeclaresSecurityAndErrors(t *testing.T) {
	contract := string(Spec())
	for _, part := range []string{"bearerAuth:", "sessionHash:", "name: x-session-hash", "bearerFormat: JWT", "USERNAME_TAKEN", "INVALID_CREDENTIALS", "ACCOUNT_PENDING", "ACCOUNT_INACTIVE", "LOCKED", "UNAUTHENTICATED", "FORBIDDEN", "WRONG_PASSWORD", "NOT_PENDING", "VALIDATION_FAILED", "ALREADY_REVIEWED", "IDEMPOTENCY_CONFLICT", "CREDIT_UNAVAILABLE", "INSUFFICIENT_CREDIT", "INSUFFICIENT_BALANCE", "MALFORMED_JSON", "PAYLOAD_TOO_LARGE", "RATE_IN_FORCE", "retry_after", "remaining"} {
		if !strings.Contains(contract, part) {
			t.Errorf("contract is missing %s", part)
		}
	}
	for _, banned := range []string{"dasbor", "setoran", "anggota", "kata sandi"} {
		if strings.Contains(strings.ToLower(contract), banned) {
			t.Errorf("contract contains the non-English word %q", banned)
		}
	}
}
