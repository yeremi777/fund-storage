package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/audit"
	"github.com/yeremi777/fund-storage/internal/dues"
)

const (
	usernameFailureLimit = 5
	ipFailureLimit       = 20
	failureWindow        = 15 * time.Minute

	userColumns = "u.id, u.username, u.name, u.role, u.status, to_char(u.joined_period, 'YYYY-MM')"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

func scanUser(row pgx.Row, extra ...any) (User, error) {
	var u User
	err := row.Scan(append([]any{&u.ID, &u.Username, &u.Name, &u.Role, &u.Status, &u.JoinedPeriod}, extra...)...)
	return u, err
}

func (r Repository) CreatePending(ctx context.Context, user NewUser) (User, error) {
	u, err := scanUser(r.pool.QueryRow(ctx, `INSERT INTO users AS u (username, password_hash, role, name, status)
		VALUES ($1, $2, 'member', $3, 'pending') RETURNING `+userColumns, user.Username, user.PasswordHash, user.Name))
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return User{}, ErrUsernameTaken
	}
	return u, err
}

// A failed attempt is recorded under per-username and per-IP locks.
func (r Repository) ReserveAttempt(ctx context.Context, username string, ipHash []byte) (Attempt, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Attempt{}, err
	}
	defer tx.Rollback(ctx)
	for _, key := range []string{fmt.Sprintf("login:user:%s", username), fmt.Sprintf("login:ip:%x", ipHash)} {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", key); err != nil {
			return Attempt{}, err
		}
	}
	window := failureWindow.Seconds()
	var userFailures, userRetry, ipFailures, ipRetry int
	err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(ceil(extract(epoch FROM min(created_at) + make_interval(secs => $2) - now())), 0)::bigint
		FROM user_login_attempts
		WHERE username = $1 AND NOT success AND created_at > now() - make_interval(secs => $2)
			AND created_at > COALESCE((SELECT max(created_at) FROM user_login_attempts WHERE username = $1 AND success), '-infinity')`,
		username, window).Scan(&userFailures, &userRetry)
	if err != nil {
		return Attempt{}, err
	}
	err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(ceil(extract(epoch FROM min(created_at) + make_interval(secs => $2) - now())), 0)::bigint
		FROM user_login_attempts
		WHERE ip_hash = $1 AND NOT success AND created_at > now() - make_interval(secs => $2)`,
		ipHash, window).Scan(&ipFailures, &ipRetry)
	if err != nil {
		return Attempt{}, err
	}
	var retryAfter int
	if userFailures >= usernameFailureLimit {
		retryAfter = userRetry
	}
	if ipFailures >= ipFailureLimit {
		retryAfter = max(retryAfter, ipRetry)
	}
	if retryAfter > 0 {
		return Attempt{}, &LockedError{RetryAfter: time.Duration(retryAfter) * time.Second}
	}
	var id int64
	if err := tx.QueryRow(ctx, "INSERT INTO user_login_attempts (username, ip_hash, success) VALUES ($1, $2, false) RETURNING id", username, ipHash).Scan(&id); err != nil {
		return Attempt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Attempt{}, err
	}
	return Attempt{ID: id, Remaining: max(0, usernameFailureLimit-userFailures-1)}, nil
}

func (r Repository) ConfirmAttempt(ctx context.Context, id int64) error {
	_, err := r.pool.Exec(ctx, "UPDATE user_login_attempts SET success = true WHERE id = $1", id)
	return err
}

func (r Repository) Credentials(ctx context.Context, username string) (Credential, error) {
	var hash string
	u, err := scanUser(r.pool.QueryRow(ctx, "SELECT "+userColumns+", u.password_hash FROM users u WHERE u.username = $1", username), &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Credential{}, ErrNotFound
	}
	return Credential{User: u, PasswordHash: hash}, err
}

// The session is issued under the user's row lock; an Admin sign-in is audited in the same transaction.
func (r Repository) CreateSession(ctx context.Context, userID string, digest []byte, expiresAt time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status, role string
	if err := tx.QueryRow(ctx, "SELECT status, role FROM users WHERE id = $1 FOR UPDATE", userID).Scan(&status, &role); err != nil {
		return err
	}
	if status != StatusActive {
		return ErrInactive
	}
	if _, err := tx.Exec(ctx, "INSERT INTO user_sessions (user_id, token_hash, expires_at) VALUES ($1, $2, $3)", userID, digest, expiresAt); err != nil {
		return err
	}
	if role == RoleAdmin {
		if err := audit.Record(ctx, tx, audit.Entry{ActorID: userID, Action: "auth.signed_in", TargetType: "user", TargetID: userID}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r Repository) SessionUser(ctx context.Context, userID string, digest []byte) (User, error) {
	u, err := scanUser(r.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM user_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.user_id = $2 AND s.revoked_at IS NULL AND s.expires_at > now() AND u.status = 'active'`, digest, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (r Repository) RevokeSession(ctx context.Context, userID string, digest []byte) error {
	_, err := r.pool.Exec(ctx, "UPDATE user_sessions SET revoked_at = now() WHERE token_hash = $1 AND user_id = $2 AND revoked_at IS NULL", digest, userID)
	return err
}

func (r Repository) PasswordHash(ctx context.Context, userID string) (string, error) {
	var hash string
	err := r.pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE id = $1", userID).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}

func (r Repository) ChangePassword(ctx context.Context, userID string, keep []byte, passwordHash string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE users SET password_hash = $2 WHERE id = $1", userID, passwordHash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE user_sessions SET revoked_at = now() WHERE user_id = $1 AND token_hash <> $2 AND revoked_at IS NULL", userID, keep); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r Repository) Pending(ctx context.Context) ([]User, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+userColumns+" FROM users u WHERE u.status = 'pending' ORDER BY u.created_at, u.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r Repository) Approve(ctx context.Context, id string, period time.Time, actorID string) (User, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	u, err := scanUser(tx.QueryRow(ctx, `UPDATE users u SET status = 'active', joined_period = $2
		WHERE u.id = $1 AND u.status = 'pending' RETURNING `+userColumns, id, period))
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return User{}, r.missingOrReviewed(ctx, id)
	}
	if err != nil {
		return User{}, err
	}
	if err := recordChange(ctx, tx, change{memberID: id, actorID: actorID, kind: dues.ChangeApproved, statusBefore: StatusPending, statusAfter: StatusActive, joinedAfter: &period}); err != nil {
		return User{}, err
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "registration.approved", TargetType: "user", TargetID: id,
		Details: map[string]any{"username": u.Username, "joined_period": period.Format("2006-01")}}); err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}

// The change is written under the member row lock; a repeated value writes no history.
func (r Repository) SetJoinedPeriod(ctx context.Context, id string, period time.Time, actorID string) (User, error) {
	return r.changeMember(ctx, id, func(tx pgx.Tx, u User) (User, error) {
		if u.JoinedPeriod != nil && *u.JoinedPeriod == period.Format("2006-01") {
			return u, nil
		}
		history, err := loadChanges(ctx, tx, id)
		if err != nil {
			return User{}, err
		}
		if last, closed := dues.FirstDeparture(history); closed && last.Before(dues.PeriodOf(period)) {
			return User{}, ErrAfterDeparture
		}
		before, err := time.Parse("2006-01", *u.JoinedPeriod)
		if err != nil {
			return User{}, err
		}
		if err := recordChange(ctx, tx, change{memberID: id, actorID: actorID, kind: dues.ChangeJoinedCorrected, statusBefore: u.Status, statusAfter: u.Status, joinedBefore: &before, joinedAfter: &period}); err != nil {
			return User{}, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "member.joined_period_corrected", TargetType: "user", TargetID: id,
			Details: map[string]any{"before": before.Format("2006-01"), "after": period.Format("2006-01")}}); err != nil {
			return User{}, err
		}
		return scanUser(tx.QueryRow(ctx, "UPDATE users u SET joined_period = $2 WHERE u.id = $1 RETURNING "+userColumns, id, period))
	})
}

// Every session of the member is revoked in the deactivation transaction.
func (r Repository) SetStatus(ctx context.Context, id, status, actorID string) (User, error) {
	return r.changeMember(ctx, id, func(tx pgx.Tx, u User) (User, error) {
		if u.Status == status {
			return u, nil
		}
		kind := dues.ChangeReactivated
		if status == StatusInactive {
			kind = dues.ChangeDeactivated
		}
		if err := recordChange(ctx, tx, change{memberID: id, actorID: actorID, kind: kind, statusBefore: u.Status, statusAfter: status}); err != nil {
			return User{}, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "member." + string(kind), TargetType: "user", TargetID: id,
			Details: map[string]any{"before": u.Status, "after": status}}); err != nil {
			return User{}, err
		}
		if status == StatusInactive {
			if _, err := tx.Exec(ctx, "UPDATE user_sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL", id); err != nil {
				return User{}, err
			}
		}
		return scanUser(tx.QueryRow(ctx, "UPDATE users u SET status = $2 WHERE u.id = $1 RETURNING "+userColumns, id, status))
	})
}

func (r Repository) changeMember(ctx context.Context, id string, apply func(pgx.Tx, User) (User, error)) (User, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	u, err := scanUser(tx.QueryRow(ctx, "SELECT "+userColumns+" FROM users u WHERE u.id = $1 FOR UPDATE", id))
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && u.Role != RoleMember):
		return User{}, ErrNotFound
	case err != nil:
		return User{}, err
	case u.Status == StatusPending:
		return User{}, ErrNotApproved
	}
	if u, err = apply(tx, u); err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}

// The registration is deleted and the decision audited in one transaction.
func (r Repository) Reject(ctx context.Context, id, actorID string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var username string
	err = tx.QueryRow(ctx, "DELETE FROM users WHERE id = $1 AND status = 'pending' RETURNING username", id).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return r.missingOrReviewed(ctx, id)
	}
	if err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "registration.rejected", TargetType: "user", TargetID: id, Details: map[string]any{"username": username}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r Repository) missingOrReviewed(ctx context.Context, id string) error {
	var exists bool
	if err := r.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)", id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrNotPending
}

func (r Repository) AdminExists(ctx context.Context) (bool, error) {
	var exists bool
	err := r.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')").Scan(&exists)
	return exists, err
}

// A created flag is reported, false when an admin already exists.
func (r Repository) SeedAdmin(ctx context.Context, user NewUser) (bool, error) {
	tag, err := r.pool.Exec(ctx, `INSERT INTO users (username, password_hash, role, name, status)
		VALUES ($1, $2, 'admin', $3, 'active') ON CONFLICT DO NOTHING`, user.Username, user.PasswordHash, user.Name)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	exists, err := r.AdminExists(ctx)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, ErrUsernameTaken
	}
	return false, nil
}
