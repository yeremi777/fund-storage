package docs

import (
	"bytes"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/yeremi777/fund-storage/internal/auth"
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
	auth.NewHandler(nil, nil).Register(&routes)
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
	for _, part := range []string{"bearerAuth:", "sessionHash:", "name: x-session-hash", "bearerFormat: JWT", "USERNAME_TAKEN", "INVALID_CREDENTIALS", "ACCOUNT_PENDING", "ACCOUNT_INACTIVE", "LOCKED", "UNAUTHENTICATED", "FORBIDDEN", "WRONG_PASSWORD", "NOT_PENDING", "VALIDATION_FAILED", "MALFORMED_JSON", "PAYLOAD_TOO_LARGE", "retry_after", "remaining"} {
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
