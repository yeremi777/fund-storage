package outflows

import (
	"bytes"
	"image"
	"image/png"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)

type upload struct {
	field       string
	contentType string
	content     []byte
}

func samplePNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func samplePDF() []byte {
	return []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
}

func pngUpload(t *testing.T) upload {
	return upload{field: "proof", contentType: "image/png", content: samplePNG(t)}
}

func multipartRequest(t *testing.T, method, target string, fields map[string]string, files ...upload) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", `form-data; name="`+f.field+`"; filename="proof"`)
		if f.contentType != "" {
			header.Set("Content-Type", f.contentType)
		}
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, target, &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}

func parsedForm(t *testing.T, fields map[string]string, files ...upload) *multipart.Form {
	t.Helper()
	r := multipartRequest(t, http.MethodPost, "/", fields, files...)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	return r.MultipartForm
}

func expenseFields(overrides map[string]string) map[string]string {
	fields := map[string]string{"amount": "70000", "category": "food", "recipient": "Warung Bu Sari", "description": "Lunch for the trip", "expense_date": "2026-12-16"}
	maps.Copy(fields, overrides)
	return fields
}
