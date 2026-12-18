-- +goose Up
CREATE TABLE dues_rates (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_period date NOT NULL CHECK (extract(day FROM from_period) = 1),
    amount bigint NOT NULL CHECK (amount > 0),
    actor_id uuid NOT NULL REFERENCES users (id),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX dues_rates_period ON dues_rates (from_period, seq DESC);

CREATE TABLE settings_changes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    seq bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    actor_id uuid NOT NULL REFERENCES users (id),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    app_name text NOT NULL CHECK (char_length(app_name) BETWEEN 1 AND 80),
    reminder_day smallint NOT NULL CHECK (reminder_day BETWEEN 1 AND 28),
    bank_name text CHECK (char_length(bank_name) BETWEEN 1 AND 100),
    account_holder text CHECK (char_length(account_holder) BETWEEN 1 AND 100),
    account_number text CHECK (account_number ~ '^[0-9]{1,40}$'),
    CHECK ((bank_name IS NULL) = (account_holder IS NULL) AND (bank_name IS NULL) = (account_number IS NULL))
);

CREATE INDEX settings_changes_confirmed ON settings_changes (confirmed_at DESC, seq DESC);

ALTER TABLE audit_events ALTER COLUMN target_id DROP NOT NULL;

CREATE INDEX audit_events_confirmed ON audit_events (confirmed_at DESC, id DESC);

CREATE TRIGGER dues_rates_final BEFORE UPDATE OR DELETE ON dues_rates FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER settings_changes_final BEFORE UPDATE OR DELETE ON settings_changes FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- +goose Down
DROP INDEX audit_events_confirmed;
DROP TABLE settings_changes;
DROP TABLE dues_rates;
