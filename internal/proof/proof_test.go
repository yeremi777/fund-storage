package proof

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func jpegBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var pdfBytes = []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")

func padded(t *testing.T, size int) []byte {
	t.Helper()
	body := append([]byte(nil), pdfBytes[:len(pdfBytes)-len("%%EOF\n")]...)
	body = append(body, bytes.Repeat([]byte(" "), size-len(body)-len("%%EOF\n"))...)
	return append(body, "%%EOF\n"...)
}

func TestReadAcceptsSupportedTypes(t *testing.T) {
	for name, tc := range map[string]struct {
		content  []byte
		declared string
		mime     string
	}{
		"png":                 {pngBytes(t), "image/png", "image/png"},
		"jpeg":                {jpegBytes(t), "image/jpeg", "image/jpeg"},
		"pdf":                 {pdfBytes, "application/pdf", "application/pdf"},
		"undeclared type":     {pngBytes(t), "", "image/png"},
		"declared with param": {pdfBytes, "application/pdf; charset=binary", "application/pdf"},
		"exactly 4 MiB":       {padded(t, 4194304), "application/pdf", "application/pdf"},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := Read(bytes.NewReader(tc.content), tc.declared)
			if err != nil {
				t.Fatal(err)
			}
			if file.MIME != tc.mime || !bytes.Equal(file.Content, tc.content) {
				t.Fatalf("got mime %q with %d bytes", file.MIME, len(file.Content))
			}
		})
	}
}

func TestReadDigestsTheContent(t *testing.T) {
	a, _ := Read(bytes.NewReader(pdfBytes), "")
	b, _ := Read(bytes.NewReader(pdfBytes), "")
	c, _ := Read(bytes.NewReader(append([]byte("%PDF-1.7\n"), pdfBytes[9:]...)), "")
	if a.Digest != b.Digest || a.Digest == c.Digest {
		t.Fatal("digest must be stable for equal content and differ for other content")
	}
}

func TestReadRejectsOneByteAboveTheLimit(t *testing.T) {
	_, err := Read(bytes.NewReader(padded(t, 4194305)), "application/pdf")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestReadStopsReadingAtTheLimit(t *testing.T) {
	source := &countingReader{}
	_, err := Read(source, "application/pdf")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
	if source.read > 4194305 {
		t.Fatalf("read %d bytes, want at most 4194305", source.read)
	}
}

type countingReader struct{ read int }

func (c *countingReader) Read(p []byte) (int, error) {
	c.read += len(p)
	return len(p), nil
}

func TestReadRejectsInvalidContent(t *testing.T) {
	png := pngBytes(t)
	jpg := jpegBytes(t)
	for name, tc := range map[string]struct {
		content  []byte
		declared string
	}{
		"empty":                {nil, "image/png"},
		"plain text":           {[]byte("hello"), "text/plain"},
		"gif":                  {[]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), "image/gif"},
		"png declared as pdf":  {png, "application/pdf"},
		"pdf declared as png":  {pdfBytes, "image/png"},
		"truncated png":        {png[:len(png)-20], "image/png"},
		"png without trailer":  {png[:len(png)-12], "image/png"},
		"truncated jpeg":       {jpg[:len(jpg)-2], "image/jpeg"},
		"jpeg header only":     {jpg[:2], "image/jpeg"},
		"pdf without eof":      {[]byte("%PDF-1.4\nbody"), "application/pdf"},
		"pdf header only":      {[]byte("%PDF-"), "application/pdf"},
		"html with image name": {[]byte("<html><script>alert(1)</script></html>"), "image/png"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Read(bytes.NewReader(tc.content), tc.declared); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want ErrInvalid", err)
			}
		})
	}
}
