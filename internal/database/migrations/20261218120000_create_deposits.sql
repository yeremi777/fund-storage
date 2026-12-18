-- +goose Up
CREATE TABLE deposits (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    member_id uuid NOT NULL REFERENCES users (id),
    idempotency_key uuid NOT NULL,
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    amount bigint NOT NULL CHECK (amount BETWEEN 1000 AND 100000000),
    method text NOT NULL CHECK (method IN ('bank_transfer', 'cash', 'e_wallet')),
    payment_date date NOT NULL,
    note text CHECK (char_length(note) BETWEEN 1 AND 500),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'rejected')),
    proof_status text NOT NULL CHECK (proof_status IN ('none', 'attached', 'awaiting_attachment')),
    submitted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    confirmed_payment_date date,
    reviewer_id uuid REFERENCES users (id),
    reviewed_at timestamptz,
    rejection_reason text CHECK (char_length(rejection_reason) BETWEEN 3 AND 500),
    UNIQUE (member_id, idempotency_key),
    CHECK (method <> 'cash' OR proof_status <> 'awaiting_attachment'),
    CHECK (status <> 'verified' OR method = 'cash' OR proof_status = 'attached'),
    CHECK ((status = 'pending') = (reviewer_id IS NULL AND reviewed_at IS NULL)),
    CHECK ((status = 'verified') = (confirmed_payment_date IS NOT NULL)),
    CHECK ((status = 'rejected') = (rejection_reason IS NOT NULL))
);

CREATE INDEX deposits_submitted ON deposits (submitted_at DESC, id DESC);
CREATE INDEX deposits_member_submitted ON deposits (member_id, submitted_at DESC, id DESC);

CREATE TABLE deposit_proofs (
    deposit_id uuid PRIMARY KEY REFERENCES deposits (id),
    mime text NOT NULL CHECK (mime IN ('image/jpeg', 'image/png', 'application/pdf')),
    size integer NOT NULL CHECK (size BETWEEN 1 AND 4194304),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    content bytea NOT NULL CHECK (octet_length(content) = size)
);

CREATE TABLE inflows (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    deposit_id uuid NOT NULL UNIQUE REFERENCES deposits (id),
    member_id uuid NOT NULL REFERENCES users (id),
    amount bigint NOT NULL CHECK (amount > 0),
    confirmed_at timestamptz NOT NULL
);

CREATE TABLE audit_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id uuid NOT NULL REFERENCES users (id),
    action text NOT NULL,
    target_type text NOT NULL,
    target_id uuid NOT NULL,
    details jsonb NOT NULL,
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- +goose StatementBegin
CREATE FUNCTION forbid_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% rows are final', TG_TABLE_NAME;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER deposit_proofs_final BEFORE UPDATE OR DELETE ON deposit_proofs FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER inflows_final BEFORE UPDATE OR DELETE ON inflows FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER audit_events_final BEFORE UPDATE OR DELETE ON audit_events FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER deposits_no_delete BEFORE DELETE ON deposits FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- +goose StatementBegin
CREATE FUNCTION deposits_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'pending' THEN
        RAISE EXCEPTION 'a reviewed deposit is final';
    END IF;
    IF (NEW.id, NEW.member_id, NEW.idempotency_key, NEW.request_digest, NEW.amount, NEW.method, NEW.payment_date, NEW.submitted_at)
        IS DISTINCT FROM (OLD.id, OLD.member_id, OLD.idempotency_key, OLD.request_digest, OLD.amount, OLD.method, OLD.payment_date, OLD.submitted_at)
        OR NEW.note IS DISTINCT FROM OLD.note THEN
        RAISE EXCEPTION 'the submitted fields of a deposit are immutable';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER deposits_guard BEFORE UPDATE ON deposits FOR EACH ROW EXECUTE FUNCTION deposits_guard();

-- +goose Down
DROP TABLE audit_events;
DROP TABLE inflows;
DROP TABLE deposit_proofs;
DROP TABLE deposits;
DROP FUNCTION deposits_guard();
DROP FUNCTION forbid_change();
