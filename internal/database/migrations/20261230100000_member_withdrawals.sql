-- +goose Up
CREATE TABLE withdrawals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    member_id uuid NOT NULL REFERENCES users (id),
    idempotency_key uuid NOT NULL,
    requested_amount bigint NOT NULL CHECK (requested_amount > 0),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    submitted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    reviewer_id uuid REFERENCES users (id),
    reviewed_at timestamptz,
    approved_amount bigint CHECK (approved_amount > 0 AND approved_amount <= requested_amount),
    credit_amount bigint CHECK (credit_amount >= 0 AND credit_amount <= approved_amount),
    payout_date date,
    verification_note text CHECK (char_length(btrim(verification_note)) BETWEEN 1 AND 500),
    rejection_reason text CHECK (char_length(btrim(rejection_reason)) BETWEEN 3 AND 500),
    UNIQUE (member_id, idempotency_key),
    CHECK ((status = 'pending' AND reviewer_id IS NULL AND reviewed_at IS NULL) OR
        (status <> 'pending' AND reviewer_id IS NOT NULL AND reviewed_at IS NOT NULL)),
    CHECK ((status = 'approved' AND approved_amount IS NOT NULL AND credit_amount IS NOT NULL AND payout_date IS NOT NULL) OR
        (status <> 'approved' AND approved_amount IS NULL AND credit_amount IS NULL AND payout_date IS NULL AND verification_note IS NULL)),
    CHECK ((status = 'rejected') = (rejection_reason IS NOT NULL))
);
CREATE UNIQUE INDEX withdrawals_pending_member ON withdrawals (member_id) WHERE status = 'pending';

CREATE TABLE withdrawal_proofs (
    withdrawal_id uuid PRIMARY KEY REFERENCES withdrawals (id),
    mime text NOT NULL CHECK (mime IN ('image/jpeg', 'image/png', 'application/pdf')),
    size integer NOT NULL CHECK (size BETWEEN 1 AND 4194304),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    content bytea NOT NULL CHECK (octet_length(content) = size)
);
CREATE TRIGGER withdrawal_proofs_final BEFORE UPDATE OR DELETE ON withdrawal_proofs FOR EACH ROW EXECUTE FUNCTION forbid_change();

ALTER TABLE outflows ADD COLUMN withdrawal_id uuid UNIQUE REFERENCES withdrawals (id);
ALTER TABLE outflows DROP CONSTRAINT outflows_check, DROP CONSTRAINT outflows_check1;
ALTER TABLE outflows ADD CONSTRAINT outflows_source_check CHECK (num_nonnulls(expense_id, refund_id, withdrawal_id) = 1),
    ADD CONSTRAINT outflows_member_check CHECK ((expense_id IS NULL) = (member_id IS NOT NULL));

-- +goose StatementBegin
CREATE FUNCTION withdrawals_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'pending' OR
       (NEW.id, NEW.member_id, NEW.idempotency_key, NEW.requested_amount, NEW.submitted_at)
       IS DISTINCT FROM (OLD.id, OLD.member_id, OLD.idempotency_key, OLD.requested_amount, OLD.submitted_at) THEN
        RAISE EXCEPTION 'withdrawal is final';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER withdrawals_guard BEFORE UPDATE ON withdrawals FOR EACH ROW EXECUTE FUNCTION withdrawals_guard();
CREATE TRIGGER withdrawals_no_delete BEFORE DELETE ON withdrawals FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- +goose Down
DROP TRIGGER withdrawals_guard ON withdrawals;
DROP FUNCTION withdrawals_guard();
ALTER TABLE outflows DROP CONSTRAINT outflows_source_check, DROP CONSTRAINT outflows_member_check;
ALTER TABLE outflows DROP COLUMN withdrawal_id;
ALTER TABLE outflows ADD CONSTRAINT outflows_check CHECK ((expense_id IS NULL) <> (refund_id IS NULL)),
    ADD CONSTRAINT outflows_check1 CHECK ((refund_id IS NULL) = (member_id IS NULL));
DROP TABLE withdrawal_proofs;
DROP TABLE withdrawals;
