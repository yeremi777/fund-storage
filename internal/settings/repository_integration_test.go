//go:build integration

package settings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

type fixture struct {
	repo  Repository
	pool  *pgxpool.Pool
	ctx   context.Context
	admin string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	f := fixture{repo: NewRepository(pool), pool: pool, ctx: context.Background()}
	if err := pool.QueryRow(f.ctx, `INSERT INTO users (username, password_hash, role, name, status) VALUES ('admin', 'x', 'admin', 'Admin', 'active') RETURNING id`).Scan(&f.admin); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func patch(t *testing.T, raw string) Patch {
	t.Helper()
	var p Patch
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCurrentReturnsTheDefaultsBeforeAnyChange(t *testing.T) {
	f := newFixture(t)
	got, err := f.repo.Current(f.ctx)
	if err != nil || got.AppName != "Fund Storage" || got.ReminderDay != 1 || got.BankName != nil {
		t.Fatalf("settings = %+v, error = %v", got, err)
	}
}

func TestUpdateKeepsLeadingZerosAndMergesLaterPatches(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"bank_name":"BCA","account_holder":"Yeremi","account_number":"0012345678"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"reminder_day":25}`))
	if err != nil || got.ReminderDay != 25 || *got.AccountNumber != "0012345678" {
		t.Fatalf("settings = %+v, error = %v", got, err)
	}
	current, err := f.repo.Current(f.ctx)
	if err != nil || *current.AccountNumber != "0012345678" || current.ReminderDay != 25 {
		t.Fatalf("current = %+v, error = %v", current, err)
	}
	if n := f.count(t, "SELECT count(*) FROM settings_changes"); n != 2 {
		t.Fatalf("history rows = %d", n)
	}
}

func TestLatestDestinationReplacesTheDisplayedAccount(t *testing.T) {
	f := newFixture(t)
	for _, account := range []string{
		`{"bank_name":"BCA","account_holder":"A","account_number":"00123"}`,
		`{"bank_name":"BNI","account_holder":"B","account_number":"00456"}`,
	} {
		if _, err := f.repo.Update(f.ctx, f.admin, patch(t, account)); err != nil {
			t.Fatal(err)
		}
	}
	current, err := f.repo.Current(f.ctx)
	if err != nil || *current.BankName != "BNI" || *current.AccountHolder != "B" || *current.AccountNumber != "00456" {
		t.Fatalf("current destination = %+v, error = %v", current, err)
	}
	if n := f.count(t, "SELECT count(*) FROM settings_changes"); n != 2 {
		t.Fatalf("history rows = %d", n)
	}
}

func TestUnchangedAndInvalidPatchesWriteNothing(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"reminder_day":1}`)); err != nil {
		t.Fatal(err)
	}
	_, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"bank_name":"BCA"}`))
	if _, ok := errors.AsType[*InvalidError](err); !ok {
		t.Fatalf("error = %v", err)
	}
	if rows, events := f.count(t, "SELECT count(*) FROM settings_changes"), f.count(t, "SELECT count(*) FROM audit_events"); rows != 0 || events != 0 {
		t.Fatalf("rows %d, events %d", rows, events)
	}
}

func TestTheAuditEventRecordsBeforeAndAfterWithoutTheRawAccountNumber(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"bank_name":"BCA","account_holder":"Yeremi","account_number":"0012345678"}`)); err != nil {
		t.Fatal(err)
	}
	var details string
	if err := f.pool.QueryRow(f.ctx, "SELECT details::text FROM audit_events WHERE action = 'settings.updated'").Scan(&details); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(details, "0012345678") || !strings.Contains(details, "****5678") {
		t.Fatalf("details = %s", details)
	}
}

func TestSettingsHistoryRowsAreFinal(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"reminder_day":5}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE settings_changes SET reminder_day = 6"); err == nil {
		t.Fatal("a settings row was updated")
	}
}

func TestTheDatabaseRefusesPartialBankDetails(t *testing.T) {
	f := newFixture(t)
	_, err := f.pool.Exec(f.ctx, "INSERT INTO settings_changes (actor_id, app_name, reminder_day, bank_name) VALUES ($1, 'A', 1, 'BCA')", f.admin)
	if err == nil {
		t.Fatal("partial bank details were stored")
	}
}

func TestAFailedAuditWriteRollsBackTheSettingsChange(t *testing.T) {
	f := newFixture(t)
	for _, statement := range []string{
		`CREATE FUNCTION refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit is unavailable'; END $$`,
		"CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_audit()",
	} {
		if _, err := f.pool.Exec(f.ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.repo.Update(f.ctx, f.admin, patch(t, `{"reminder_day":25}`)); err == nil {
		t.Fatal("update succeeded without an audit event")
	}
	if rows := f.count(t, "SELECT count(*) FROM settings_changes"); rows != 0 {
		t.Fatalf("history rows = %d", rows)
	}
}
