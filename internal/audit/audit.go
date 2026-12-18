package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	DefaultLimit = 200
	MaxLimit     = 1000
)

var ErrBadCursor = errors.New("cursor is not valid")

// A change that was committed, as the Admin reads it.
type Event struct {
	ID          int64
	ActorID     string
	Action      string
	TargetType  string
	TargetID    *string
	Details     json.RawMessage
	ConfirmedAt time.Time
}

// The new event to write inside the transaction of the change it describes; an empty TargetID is stored as no target.
type Entry struct {
	ActorID    string
	Action     string
	TargetType string
	TargetID   string
	Details    map[string]any
}

// A position in the descending order of confirmation time and event ID.
type Cursor struct {
	At time.Time
	ID int64
}

func (c Cursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d.%d", c.At.UnixMicro(), c.ID)))
}

func ParseCursor(raw string) (Cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, ErrBadCursor
	}
	micros, id, found := strings.Cut(string(decoded), ".")
	at, atErr := strconv.ParseInt(micros, 10, 64)
	eventID, idErr := strconv.ParseInt(id, 10, 64)
	if !found || atErr != nil || idErr != nil || eventID < 1 {
		return Cursor{}, ErrBadCursor
	}
	return Cursor{At: time.UnixMicro(at).UTC(), ID: eventID}, nil
}

// The event is written in the transaction of the change it describes.
func Record(ctx context.Context, tx pgx.Tx, e Entry) error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	details, err := json.Marshal(e.Details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO audit_events (actor_id, action, target_type, target_id, details) VALUES ($1, $2, $3, NULLIF($4::text, '')::uuid, $5)",
		e.ActorID, e.Action, e.TargetType, e.TargetID, details)
	return err
}
