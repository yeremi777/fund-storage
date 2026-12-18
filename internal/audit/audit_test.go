package audit

import (
	"testing"
	"time"
)

func TestCursorRoundTripKeepsMicrosecondsAndID(t *testing.T) {
	in := Cursor{At: time.Date(2026, 12, 18, 9, 30, 15, 123456000, time.UTC), ID: 42}
	out, err := ParseCursor(in.String())
	if err != nil {
		t.Fatal(err)
	}
	if !out.At.Equal(in.At) || out.ID != in.ID {
		t.Fatalf("cursor = %+v, want %+v", out, in)
	}
}

func TestParseCursorRejectsMalformedValues(t *testing.T) {
	for _, raw := range []string{"", "!!!", "bm90LWEtY3Vyc29y", "MTIzLTQ1", "MTIzLjA"} {
		if _, err := ParseCursor(raw); err == nil {
			t.Errorf("ParseCursor(%q) accepted a malformed cursor", raw)
		}
	}
}
