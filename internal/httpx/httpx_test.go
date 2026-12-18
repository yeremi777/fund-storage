package httpx

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type pingStub struct {
	err      error
	deadline time.Duration
}

func (p *pingStub) Ping(ctx context.Context) error {
	if d, ok := ctx.Deadline(); ok {
		p.deadline = time.Until(d)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return p.err
}

func TestHealth(t *testing.T) {
	p := &pingStub{}
	h := Handler(p, nil, nil)
	for _, tc := range []struct {
		err    error
		status int
		body   string
	}{{nil, 200, "{\"status\":\"ok\"}\n"}, {errors.New("offline"), 503, "{\"status\":\"unavailable\"}\n"}, {nil, 200, "{\"status\":\"ok\"}\n"}} {
		p.err = tc.err
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if p.deadline <= 0 || p.deadline > time.Second {
			t.Fatalf("ping deadline = %v", p.deadline)
		}
	}
}

func TestHealthHonoursRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	Handler(&pingStub{}, nil, nil).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil).WithContext(ctx))
	if w.Code != 503 {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestDocsAndErrors(t *testing.T) {
	spec := []byte("openapi: 3.1.0\n")
	h := Handler(&pingStub{}, spec, nil)
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/docs/openapi.yaml", 200, "openapi: 3.1.0\n"},
		{"GET", "/missing", 404, "{\"error\":{\"code\":\"NOT_FOUND\",\"message\":\"Route was not found.\"}}\n"},
		{"POST", "/healthz", 405, "{\"error\":{\"code\":\"METHOD_NOT_ALLOWED\",\"message\":\"Method is not allowed on this route.\"}}\n"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Fatalf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	for _, target := range []string{"/docs", "/docs/", "/docs/index.html"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		page := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("%s = %d %q", target, w.Code, w.Header().Get("Content-Type"))
		}
		for _, want := range []string{"<title>Fund Storage - Swagger UI</title>", "url: '/docs/openapi.yaml'", "layout: 'StandaloneLayout'", ".dark-mode-toggle", "swagger-ui-standalone-preset.js"} {
			if !strings.Contains(page, want) {
				t.Fatalf("%s is missing %q", target, want)
			}
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/docs/other", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), "NOT_FOUND") {
		t.Fatalf("/docs/other = %d %s", w.Code, w.Body.String())
	}
}

func TestDocsPageStartsDark(t *testing.T) {
	if !strings.Contains(docsPage, "document.documentElement.classList.contains('dark-mode')") || !strings.Contains(docsPage, ".dark-mode-toggle button") {
		t.Fatal("docs page does not switch to dark mode on load")
	}
}

func TestRootGreets(t *testing.T) {
	h := Handler(&pingStub{}, nil, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "Hello World" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Location") != "" {
		t.Fatalf("root = %d %q %q", w.Code, w.Body.String(), w.Header().Get("Content-Type"))
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/", nil))
	if w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Fatalf("POST / = %d allow=%q", w.Code, w.Header().Get("Allow"))
	}
}

func TestMethodNotAllowedListsMethods(t *testing.T) {
	h := Handler(&pingStub{}, nil, func(mux Mux) {
		mux.HandleFunc("POST /items", func(http.ResponseWriter, *http.Request) {})
		mux.HandleFunc("DELETE /items", func(http.ResponseWriter, *http.Request) {})
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items", nil))
	if w.Code != 405 || w.Header().Get("Allow") != "POST, DELETE" {
		t.Fatalf("status=%d allow=%q", w.Code, w.Header().Get("Allow"))
	}
}

func TestDecodeJSON(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	for _, tc := range []struct {
		name, input string
		status      int
		code        string
	}{
		{"valid", `{"name":"a"}`, 200, ""},
		{"malformed", `{"name":`, 400, "MALFORMED_JSON"},
		{"unknown field", `{"name":"a","extra":1}`, 400, "MALFORMED_JSON"},
		{"trailing", `{"name":"a"} {}`, 400, "MALFORMED_JSON"},
		{"wrong type", `{"name":1}`, 400, "MALFORMED_JSON"},
		{"too large", `{"name":"` + strings.Repeat("a", 1<<20) + `"}`, 413, "PAYLOAD_TOO_LARGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			got, ok := DecodeJSON[body](w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.input)))
			if tc.status == 200 {
				if !ok || got.Name != "a" {
					t.Fatalf("got = %+v, ok = %v", got, ok)
				}
				return
			}
			if ok || w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("ok=%v status=%d body=%s", ok, w.Code, w.Body.String())
			}
		})
	}
}

func TestWriteErrorDetails(t *testing.T) {
	w := httptest.NewRecorder()
	WriteErrorDetails(w, http.StatusTooManyRequests, "LOCKED", "Too many attempts.", map[string]any{"retry_after": 30})
	want := "{\"error\":{\"code\":\"LOCKED\",\"details\":{\"retry_after\":30},\"message\":\"Too many attempts.\"}}\n"
	if w.Code != 429 || w.Body.String() != want || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	WriteError(w, http.StatusNotFound, "NOT_FOUND", "Gone.")
	if strings.Contains(w.Body.String(), "details") {
		t.Fatalf("body = %s", w.Body.String())
	}
}

func multipartRequest(t *testing.T, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}

func TestDecodeMultipart(t *testing.T) {
	t.Run("fields are read", func(t *testing.T) {
		w := httptest.NewRecorder()
		form, ok := DecodeMultipart(w, multipartRequest(t, map[string]string{"amount": "1000"}))
		if !ok || form.Value["amount"][0] != "1000" {
			t.Fatalf("ok=%v body=%s", ok, w.Body.String())
		}
	})
	base := int(multipartRequest(t, map[string]string{"pad": ""}).ContentLength)
	for name, tc := range map[string]struct {
		pad    int
		status int
	}{
		"body of exactly 5 MiB is read":    {5<<20 - base, http.StatusOK},
		"body one byte above 5 MiB is 413": {5<<20 - base + 1, http.StatusRequestEntityTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			_, ok := DecodeMultipart(w, multipartRequest(t, map[string]string{"pad": strings.Repeat("x", tc.pad)}))
			if ok != (tc.status == http.StatusOK) || (!ok && (w.Code != tc.status || !strings.Contains(w.Body.String(), `"PAYLOAD_TOO_LARGE"`))) {
				t.Fatalf("ok=%v status=%d body=%s", ok, w.Code, w.Body.String())
			}
		})
	}
	for name, tc := range map[string]struct{ contentType, body string }{
		"json body":        {"application/json", `{"amount":1000}`},
		"missing boundary": {"multipart/form-data", "x"},
		"truncated body":   {"multipart/form-data; boundary=b", "--b\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\nvalue"},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()
			if _, ok := DecodeMultipart(w, r); ok || w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"VALIDATION_FAILED"`) {
				t.Fatalf("ok=%v status=%d body=%s", ok, w.Code, w.Body.String())
			}
		})
	}
}
