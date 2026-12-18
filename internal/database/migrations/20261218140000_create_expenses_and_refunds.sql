-- +goose Up
CREATE TABLE dues_rates (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_period date NOT NULL CHECK (extract(day FROM from_period) = 1),
    amount bigint NOT NULL CHECK (amount > 0),
    actor_id uuid NOT NULL REFERENCES users (id),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX dues_rates_period ON dues_rates (from_period, seq DESC);

CREATE TABLE expenses (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_id uuid NOT NULL REFERENCES users (id),
    idempotency_key uuid NOT NULL,
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    amount bigint NOT NULL CHECK (amount BETWEEN 1 AND 1000000000),
    category text NOT NULL CHECK (category IN ('transportation', 'accommodation', 'food', 'attraction_tickets', 'administration', 'other')),
    recipient text NOT NULL CHECK (char_length(recipient) BETWEEN 1 AND 200),
    description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 200),
    expense_date date NOT NULL,
    confirmed_at timestamptz NOT NULL,
    UNIQUE (actor_id, idempotency_key)
);

CREATE TABLE expense_proofs (
    expense_id uuid PRIMARY KEY REFERENCES expenses (id),
    mime text NOT NULL CHECK (mime IN ('image/jpeg', 'image/png', 'application/pdf')),
    size integer NOT NULL CHECK (size BETWEEN 1 AND 4194304),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    content bytea NOT NULL CHECK (octet_length(content) = size)
);

CREATE TABLE refunds (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    member_id uuid NOT NULL REFERENCES users (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    idempotency_key uuid NOT NULL,
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    amount bigint NOT NULL CHECK (amount > 0),
    refund_date date NOT NULL,
    confirmed_at timestamptz NOT NULL,
    UNIQUE (actor_id, idempotency_key)
);

CREATE INDEX refunds_member ON refunds (member_id, confirmed_at);

CREATE TABLE outflows (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    expense_id uuid UNIQUE REFERENCES expenses (id),
    refund_id uuid UNIQUE REFERENCES refunds (id),
    member_id uuid REFERENCES users (id),
    amount bigint NOT NULL CHECK (amount > 0),
    confirmed_at timestamptz NOT NULL,
    CHECK ((expense_id IS NULL) <> (refund_id IS NULL)),
    CHECK ((refund_id IS NULL) = (member_id IS NULL))
);

CREATE TRIGGER expenses_final BEFORE UPDATE OR DELETE ON expenses FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER expense_proofs_final BEFORE UPDATE OR DELETE ON expense_proofs FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER refunds_final BEFORE UPDATE OR DELETE ON refunds FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER outflows_final BEFORE UPDATE OR DELETE ON outflows FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- +goose Down
DROP TABLE outflows;
DROP TABLE refunds;
DROP TABLE expense_proofs;
DROP TABLE expenses;
DROP TABLE dues_rates;
