package proof

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
)

const MaxSize = 4 << 20

var (
	ErrTooLarge = errors.New("proof exceeds the size limit")
	ErrInvalid  = errors.New("proof is not a valid JPEG, PNG or PDF file")
)

var (
	pngTrailer = []byte{0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82}
	jpegEnd    = []byte{0xff, 0xd9}
	pdfEnd     = []byte("%%EOF")
)

type File struct {
	MIME    string
	Content []byte
	Digest  [sha256.Size]byte
}

// The type is detected from the content and must match any declared type.
func Read(r io.Reader, declaredType string) (File, error) {
	content, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return File{}, err
	}
	if len(content) > MaxSize {
		return File{}, ErrTooLarge
	}
	detected := http.DetectContentType(content)
	if declaredType != "" {
		declared, _, err := mime.ParseMediaType(declaredType)
		if err != nil || declared != detected {
			return File{}, ErrInvalid
		}
	}
	if !wellFormed(detected, content) {
		return File{}, ErrInvalid
	}
	return File{MIME: detected, Content: content, Digest: sha256.Sum256(content)}, nil
}

func wellFormed(mimeType string, content []byte) bool {
	switch mimeType {
	case "image/png":
		_, err := png.DecodeConfig(bytes.NewReader(content))
		return err == nil && bytes.HasSuffix(content, pngTrailer)
	case "image/jpeg":
		_, err := jpeg.DecodeConfig(bytes.NewReader(content))
		return err == nil && bytes.HasSuffix(bytes.TrimRight(content, "\x00"), jpegEnd)
	case "application/pdf":
		return bytes.Contains(content[max(0, len(content)-1024):], pdfEnd)
	}
	return false
}
