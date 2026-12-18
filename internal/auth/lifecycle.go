package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yeremi777/fund-storage/internal/dues"
)

type change struct {
	memberID     string
	actorID      string
	kind         dues.ChangeKind
	statusBefore string
	statusAfter  string
	joinedBefore *time.Time
	joinedAfter  *time.Time
}

func recordChange(ctx context.Context, tx pgx.Tx, c change) error {
	_, err := tx.Exec(ctx, `INSERT INTO member_changes (member_id, kind, actor_id, status_before, status_after, joined_before, joined_after)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, c.memberID, string(c.kind), c.actorID, c.statusBefore, c.statusAfter, c.joinedBefore, c.joinedAfter)
	return err
}

// The recorded membership changes of a member in sequence order.
func LoadChanges(ctx context.Context, tx pgx.Tx, memberID string) ([]dues.Change, error) {
	rows, err := tx.Query(ctx, `SELECT kind, confirmed_at, joined_after, kind = 'baseline' AND status_after = 'inactive'
		FROM member_changes WHERE member_id = $1 ORDER BY seq`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []dues.Change
	for rows.Next() {
		var c dues.Change
		var kind string
		var joined *time.Time
		if err := rows.Scan(&kind, &c.At, &joined, &c.Inactive); err != nil {
			return nil, err
		}
		c.Kind = dues.ChangeKind(kind)
		if joined != nil {
			c.Joined = dues.Period{Year: joined.Year(), Month: joined.Month()}
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}
